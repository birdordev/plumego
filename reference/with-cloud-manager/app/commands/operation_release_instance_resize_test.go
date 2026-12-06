package commands

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestResizeWitnessAdmissionBindsCandidateAndLocalLedger(t *testing.T) {
	c := resizeReleaseCasePair(provider.HuaweiECS, "account", "region")[0]
	now := time.Now().UTC()
	revision := strings.Repeat("a", 40)
	policy := operationReleasePolicy{Tenant: "tenant", Project: "project", Revision: revision, From: now.Add(-time.Minute), Until: now.Add(time.Minute), RequireRolloutCoverage: true}
	account := operations.AccountRollout{Account: c.Account, Provider: c.Provider, CredentialRevision: 3,
		RolloutPolicy: operations.RolloutPolicy{Revision: 2, Rules: []operations.RolloutRule{{Region: c.Region, Action: c.Action}}}}
	for _, scenario := range []string{"match", "wrong build", "wrong ownership", "different local binding", "rotated credentials", "disabled action", "not queued"} {
		t.Run(scenario, func(t *testing.T) {
			intent := operations.InstanceResizeView{CurrentType: c.InstanceResize.CurrentType, TargetType: c.InstanceResize.TargetType, OwnershipRevision: 1}
			candidate := operations.Operation{ID: "resize", Account: c.Account, Region: c.Region, AssetID: c.Target.AssetID,
				Status: "queued", Action: c.Action, ResourceKind: provider.Instance, InstanceResizeIntent: &intent, CreatedAt: now,
				RolloutBinding: &operations.OperationRolloutBinding{Destination: account.Version()}}
			local := candidate
			current := account
			build := revision
			switch scenario {
			case "wrong build":
				build = strings.Repeat("b", 40)
			case "wrong ownership":
				local.InstanceResizeIntent = new(intent)
				local.InstanceResizeIntent.OwnershipRevision++
			case "different local binding":
				local.RolloutBinding = nil
			case "rotated credentials":
				current.CredentialRevision++
			case "disabled action":
				current.Rules = []operations.RolloutRule{}
			case "not queued":
				candidate.Status = "observing"
			}
			capture, err := cloud.NewResizeReceiptCapture(cloud.ResizeReceiptCaptureTarget{Tenant: policy.Tenant, Project: policy.Project,
				Operation: candidate.ID, Case: c.Name, Provider: c.Provider, Account: c.Account, Region: c.Region, PolicySHA256: strings.Repeat("c", 64),
				ProviderVersion: c.ProviderAPIVersion, ReceiptSource: c.InstanceResize.ReceiptSource, From: policy.From, Until: policy.Until,
				Change: provider.InstanceResize{ID: candidate.AssetID, CurrentType: intent.CurrentType, TargetType: intent.TargetType}})
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data any
				w.Header().Set(models.BuildRevisionHeader, build)
				switch r.URL.Path {
				case "/operations/resize":
					data = candidate
				case "/operation-rollout":
					data = operations.ProjectRolloutSnapshot{Tenant: policy.Tenant, Project: policy.Project, AsOf: time.Now().UTC(),
						Accounts: []operations.AccountRollout{current}, Recovery: &dbschema.OperationRecoveryState{}}
				default:
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			project, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			err = verifyResizeWitnessAdmission(t.Context(), project, policy, c, candidate.ID, releaseFixtureToken,
				&releaseRevisionTransport{next: server.Client().Transport, expected: revision}, capture,
				func(context.Context) (operations.Operation, error) { return local, nil })
			if (err == nil) != (scenario == "match") {
				t.Fatalf("unexpected capture admission: %v", err)
			}
		})
	}
}

func TestOperationReleaseRequiresApprovedInstanceResizeEvidence(t *testing.T) {
	policy := operationReleasePolicy{RequireRolloutCoverage: true, RequireAPIRevision: true, RequireWorkerRevision: true}
	approved := operationReleaseCase{Action: "resize-instance", ExpectedStatus: "succeeded", Provider: provider.HuaweiECS,
		ProviderAPIVersion: "v1", Target: &releaseOperationTarget{ResourceKind: provider.Instance, AssetID: "instance-fixture"},
		InstanceResize: &releaseInstanceResizeCase{CurrentType: "c6.large.2", TargetType: "c6.xlarge.2", ReceiptSource: "audit"}}
	for _, tc := range []struct {
		name string
		edit func(*operationReleasePolicy, *operationReleaseCase)
	}{
		{"missing evidence", func(_ *operationReleasePolicy, c *operationReleaseCase) { c.InstanceResize = nil }},
		{"missing target", func(_ *operationReleasePolicy, c *operationReleaseCase) { c.Target = nil }},
		{"missing API version", func(_ *operationReleasePolicy, c *operationReleaseCase) { c.ProviderAPIVersion = "" }},
		{"missing build", func(p *operationReleasePolicy, _ *operationReleaseCase) { p.RequireWorkerRevision = false }},
		{"wrong provider", func(_ *operationReleasePolicy, c *operationReleaseCase) { c.Provider = "aws-ec2" }},
		{"same flavor", func(_ *operationReleasePolicy, c *operationReleaseCase) {
			c.InstanceResize.TargetType = c.InstanceResize.CurrentType
		}},
		{"unknown source", func(_ *operationReleasePolicy, c *operationReleaseCase) { c.InstanceResize.ReceiptSource = "guessed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate, configured := approved, policy
			candidate.InstanceResize = new(*approved.InstanceResize)
			tc.edit(&configured, &candidate)
			if validReleaseInstanceResizeCase(configured, candidate) {
				t.Fatal("unbound instance resize policy was accepted")
			}
		})
	}
	if !validReleaseInstanceResizeCase(policy, approved) {
		t.Fatal("approved instance resize policy was rejected")
	}
	policy.RequireRolloutCoverage = false
	approved.InstanceResize = nil
	if !validReleaseInstanceResizeCase(policy, approved) {
		t.Fatal("legacy verification policy was rejected")
	}
}

func TestOperationReleaseRequiresBothResizeReceiptSourcesForEachRollout(t *testing.T) {
	base, err := url.Parse("https://release.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*operationReleasePolicy)
		pass bool
	}{
		{name: "paired", pass: true},
		{name: "native only", edit: func(p *operationReleasePolicy) { p.Cases = p.Cases[:1] }},
		{name: "audit only", edit: func(p *operationReleasePolicy) { p.Cases = p.Cases[1:] }},
		{name: "other region", edit: func(p *operationReleasePolicy) { p.Cases[1].Region = "cn-north-1" }},
		{name: "other account", edit: func(p *operationReleasePolicy) { p.Cases[1].Account = "different" }},
		{name: "other provider", edit: func(p *operationReleasePolicy) { p.Cases[1].Provider = provider.AlibabaECS }},
		{name: "other API version", edit: func(p *operationReleasePolicy) { p.Cases[1].ProviderAPIVersion = "v2" }},
		{name: "other requested size", edit: func(p *operationReleasePolicy) { p.Cases[1].InstanceResize.TargetType = "c6.2xlarge.2" }},
		{name: "reverse resize", edit: func(p *operationReleasePolicy) {
			change := p.Cases[1].InstanceResize
			change.TargetType, change.CurrentType = change.CurrentType, change.TargetType
		}},
		{name: "non-rollout single case", pass: true, edit: func(p *operationReleasePolicy) {
			p.RequireRolloutCoverage = false
			p.Cases = p.Cases[:1]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleasePlanFixture(t)
			f.policy.APIBase, f.policy.ReviewerPublicKey = base.String(), strings.Repeat("a", 64)
			f.policy.RequireWorkerRevision = true
			f.policy.Cases = resizeReleaseCasePair(provider.HuaweiECS, "huawei", "cn-north-4")
			if tc.edit != nil {
				tc.edit(&f.policy)
			}
			_, _, err := readOperationReleasePolicy(marshalReleasePreflightFixture(t, f.policy), base, f.policy.Tenant, f.policy.Project)
			if (err == nil) != tc.pass || err != nil && !strings.Contains(err.Error(), "native and audit") {
				t.Fatalf("resize rollout policy passed=%t, error=%v", err == nil, err)
			}
		})
	}
}

func TestResizeRolloutRequiresBothProofsFromCurrentVersion(t *testing.T) {
	for _, vendor := range []string{provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS} {
		t.Run(vendor, func(t *testing.T) {
			for _, tc := range []struct {
				name, missing string
			}{
				{name: "current pair"},
				{name: "missing audit proof", missing: "audit"},
				{name: "audit credential rotated", missing: "audit"},
				{name: "native policy republished", missing: "native"},
				{name: "native predates thaw", missing: "native"},
				{name: "audit on thaw boundary", missing: "audit"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					cases := resizeReleaseCasePair(vendor, "resize-account", "region-1")
					account := operations.AccountRollout{Account: cases[0].Account, Provider: vendor, CredentialRevision: 7,
						RolloutPolicy: operations.RolloutPolicy{Revision: 3, Rules: []operations.RolloutRule{{Region: cases[0].Region, Action: cases[0].Action}}}}
					snapshot := &operations.ProjectRolloutSnapshot{AsOf: time.Now().UTC(), Accounts: []operations.AccountRollout{account},
						Recovery: &dbschema.OperationRecoveryState{}}
					native := operations.OperationRolloutBinding{Destination: account.Version()}
					audit := native
					first, second := snapshot.AsOf.Add(-2*time.Minute), snapshot.AsOf.Add(-time.Minute)
					switch tc.name {
					case "audit credential rotated":
						audit.Destination.CredentialRevision--
					case "native policy republished":
						native.Destination.PolicyRevision--
					case "native predates thaw":
						snapshot.Recovery.ThawedAt = first.Add(time.Second)
					case "audit on thaw boundary":
						first, second = second, first
						snapshot.Recovery.ThawedAt = second
					}
					verified := map[string]releaseVerifiedOperation{
						cases[0].Name: {binding: &native, dispatchEvent: operations.OperationEvent{RecordedAt: first}, operation: operations.Operation{ResourceKind: provider.Instance}},
						cases[1].Name: {binding: &audit, dispatchEvent: operations.OperationEvent{RecordedAt: second}, operation: operations.Operation{ResourceKind: provider.Instance}},
					}
					if tc.name == "missing audit proof" {
						delete(verified, cases[1].Name)
					}
					report := verifyReleaseRollout(snapshot, cases, verified, nil, false)
					want := tc.missing == ""
					if report.Passed != want || want && len(report.Issues) != 0 {
						t.Fatalf("rollout passed=%t, issues=%+v", report.Passed, report.Issues)
					}
					if !want && (len(report.Issues) != 1 || report.Issues[0].Code != "rollout_resize_receipt_source_unverified" ||
						report.Issues[0].Provider != vendor || report.Issues[0].Account != account.Account || !strings.HasSuffix(report.Issues[0].Case, tc.missing)) {
						t.Fatalf("rollout did not identify the missing %s proof: %+v", tc.missing, report.Issues)
					}
				})
			}
		})
	}
}

func resizeReleaseCasePair(vendor, account, region string) []operationReleaseCase {
	return []operationReleaseCase{
		{Name: "resize-native", Provider: vendor, Account: account, Region: region, Action: "resize-instance",
			ExpectedStatus: "succeeded", ProviderAPIVersion: "v1", Target: &releaseOperationTarget{ResourceKind: provider.Instance, AssetID: "test-native"},
			InstanceResize: &releaseInstanceResizeCase{CurrentType: "c6.large.2", TargetType: "c6.xlarge.2", ReceiptSource: "native"}},
		{Name: "resize-audit", Provider: vendor, Account: account, Region: region, Action: "resize-instance",
			ExpectedStatus: "succeeded", ProviderAPIVersion: "v1", Target: &releaseOperationTarget{ResourceKind: provider.Instance, AssetID: "test-audit"},
			InstanceResize: &releaseInstanceResizeCase{CurrentType: "c6.large.2", TargetType: "c6.xlarge.2", ReceiptSource: "audit"}},
	}
}

func TestSignedResizeRolloutRequiresCurrentEvidenceForBothReceiptSources(t *testing.T) {
	for _, staleAudit := range []bool{false, true} {
		name := "current pair"
		if staleAudit {
			name = "signed audit from older credentials"
		}
		t.Run(name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.Cases = resizeReleaseCasePair(provider.HuaweiECS, "huawei", "cn-north-4")
			f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision, f.policy.RequireRolloutCoverage = true, true, true
			for i, c := range f.policy.Cases {
				record := &f.records[i]
				record.Name, record.Operation, record.AssetID = c.Name, "op-"+c.Name, c.Target.AssetID
				record.ProviderRequestID, record.ProviderAPIVersion = "receipt-"+c.Name, c.ProviderAPIVersion
			}
			account := operations.AccountRollout{Account: "huawei", Provider: provider.HuaweiECS, CredentialRevision: 3,
				RolloutPolicy: operations.RolloutPolicy{Revision: 2, Rules: []operations.RolloutRule{{Action: "resize-instance", Region: "cn-north-4"}}}}
			f.rollout = &operations.ProjectRolloutSnapshot{AsOf: f.policy.Until, Tenant: f.policy.Tenant, Project: f.policy.Project,
				Recovery: &dbschema.OperationRecoveryState{}, Accounts: []operations.AccountRollout{account}}
			f.headers = func(_ *http.Request, h http.Header) { h.Set(models.BuildRevisionHeader, f.policy.Revision) }
			started := f.policy.From.Add(time.Minute)
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				switch value := data.(type) {
				case operations.Operation:
					value.ResourceKind, value.OutcomeReason = provider.Instance, operations.InstanceTypeObserved
					value.InstanceResizeIntent = &operations.InstanceResizeView{CurrentType: "c6.large.2", TargetType: "c6.xlarge.2", OwnershipRevision: 1}
					value.RolloutBinding = &operations.OperationRolloutBinding{Destination: account.Version()}
					if value.AssetID == f.policy.Cases[1].Target.AssetID {
						value.OutcomeReason = operations.InstanceTypeObservedFromAudit
						if staleAudit {
							value.RolloutBinding.Destination.CredentialRevision--
						}
					}
					return http.StatusOK, value
				case operations.EventPage:
					if value.HasMore {
						value.Events = append([]operations.OperationEvent{
							{Sequence: 5, Status: "awaiting_approval", RecordedAt: started},
							{Sequence: 6, Status: "queued", RecordedAt: started},
						}, value.Events...)
					} else {
						value.Events = append([]operations.OperationEvent{{Sequence: 8, Status: "observing", RecordedAt: started.Add(20 * time.Second)}}, value.Events...)
					}
					return http.StatusOK, value
				default:
					return http.StatusOK, data
				}
			})
			report, err := f.run(t, server, func(payload []byte) []byte {
				var bundle signedOperationEvidence
				if err := json.Unmarshal(payload, &bundle); err != nil {
					t.Fatal(err)
				}
				for i, c := range f.policy.Cases {
					entry := &bundle.Cases[i]
					raw := marshalReleasePreflightFixture(t, releaseInstanceResizeResult{Version: 1,
						PolicySHA256: bundle.PolicySHA256, Case: c.Name, Operation: entry.Operation, Provider: c.Provider, Account: c.Account,
						Region: c.Region, ProviderAPIVersion: c.ProviderAPIVersion, AssetID: entry.AssetID, CurrentType: c.InstanceResize.CurrentType,
						TargetType: c.InstanceResize.TargetType, ReceiptSource: c.InstanceResize.ReceiptSource, PowerState: "stopped", WriteAttempts: 1,
						ReceiptSHA256: releaseSHA256([]byte(entry.ProviderRequestID)), RequestedAt: started.Add(time.Second),
						AcceptedAt: started.Add(2 * time.Second), ObservedAt: started.Add(25 * time.Second)})
					writeReleaseFixture(t, f.root, entry.RawResult.Path, raw)
					entry.RawResult.SHA256 = releaseSHA256(raw)
				}
				return marshalReleasePreflightFixture(t, bundle)
			}, nil)
			if len(report.Cases) != 2 || !report.Cases[0].Passed || !report.Cases[1].Passed || report.RolloutCoverage == nil {
				t.Fatalf("signed cases were not verified: %+v, err=%v", report.Cases, err)
			}
			if report.Passed == staleAudit || report.RolloutCoverage.Passed == staleAudit || (err == nil) == staleAudit {
				t.Fatalf("unexpected paired release report: %+v, err=%v", report.RolloutCoverage, err)
			}
			if issues := report.RolloutCoverage.Issues; staleAudit &&
				(len(issues) != 1 || issues[0].Case != "resize-audit" || issues[0].Code != "rollout_resize_receipt_source_unverified") {
				t.Fatalf("older audit evidence was not identified: %+v", issues)
			}
		})
	}
}
