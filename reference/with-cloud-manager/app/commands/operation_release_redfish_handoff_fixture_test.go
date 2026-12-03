package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type redfishHandoffFixture struct {
	releaseGateFixture
	deployment                    operations.BareMetalDeployment
	reclaim                       reclaimReleaseFixture
	shutdownBefore, shutdownAfter cloud.RedfishHardwareEvidence
	admission                     [3]operations.BareMetalChangeAdmission
	files                         releaseRedfishHandoffArchive
}

func newRedfishHandoffFixture(t *testing.T) redfishHandoffFixture {
	t.Helper()
	gate, deployment := redfishDeploymentReleaseFixture(t)
	f := redfishHandoffFixture{releaseGateFixture: gate, deployment: deployment, reclaim: newReclaimReleaseFixture()}
	base := f.policy.From
	boot := f.policy.Cases[0]
	shutdown := boot
	shutdown.Name, shutdown.Action = "shutdown", "shutdown-bare-metal"
	shutdown.RedfishPower, shutdown.RedfishDeployment = &boot.RedfishDeployment.releaseRedfishChangeCase, nil
	f.policy.Cases = append(f.policy.Cases, shutdown)
	f.records = append(f.records, operationEvidenceRecord{
		Name: "shutdown", Operation: "op-shutdown", AssetID: boot.Target.AssetID, ProviderAPIVersion: boot.ProviderAPIVersion, Failures: f.records[0].Failures,
		LoadProfile: writeReclaimFixtureFile(t, f.root, "shutdown-load.json", []byte("shutdown load")),
		RawResult:   writeReclaimFixtureFile(t, f.root, "shutdown-raw.json", []byte("shutdown raw")),
		Rollback:    writeReclaimFixtureFile(t, f.root, "shutdown-rollback.json", []byte("shutdown rollback")),
	})
	raw, err := os.ReadFile(filepath.Join(f.root, f.records[0].RedfishDeployment.After.Path))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &f.shutdownBefore); err != nil {
		t.Fatal(err)
	}
	f.shutdownAfter = f.shutdownBefore
	f.shutdownBefore.StartedAt, f.shutdownBefore.CheckedAt = base.Add(5*time.Minute+15*time.Second), base.Add(5*time.Minute+16*time.Second)
	f.shutdownAfter.StartedAt, f.shutdownAfter.CheckedAt = base.Add(7*time.Minute+10*time.Second), base.Add(7*time.Minute+11*time.Second)
	f.shutdownAfter.Observation.PowerState = "off"

	r := &f.reclaim
	shift := base.Add(8 * time.Minute).Sub(r.policy.From)
	r.policy.From, r.policy.Until, r.policy.APIRevision = base.Add(6*time.Minute), base.Add(30*time.Minute), f.policy.Revision
	r.policy.Account, r.policy.Site, r.policy.SystemID, r.policy.OwnershipRevision = boot.Account, boot.Region, boot.Target.AssetID, 2
	r.receipt.Account, r.receipt.Site, r.receipt.SystemID, r.receipt.OwnershipRevision = r.policy.Account, r.policy.Site, r.policy.SystemID, 2
	r.sanitization.reclaimReleaseTarget, r.isolation.reclaimReleaseTarget = r.policy.reclaimReleaseTarget, r.policy.reclaimReleaseTarget
	r.receipt.RequestedAt = r.receipt.RequestedAt.Add(shift)
	r.receipt.ReviewedAt, r.receipt.ClaimedAt, r.receipt.VerifiedAt =
		new(r.receipt.ReviewedAt.Add(shift)), new(r.receipt.ClaimedAt.Add(shift)), new(r.receipt.VerifiedAt.Add(shift))
	for i := range r.sanitization.Disks {
		disk := &r.sanitization.Disks[i]
		disk.StartedAt, disk.CompletedAt = disk.StartedAt.Add(shift), disk.CompletedAt.Add(shift)
	}
	for i := range r.isolation.Networks {
		probe := &r.isolation.Networks[i]
		probe.From, probe.Through = probe.From.Add(shift), probe.Through.Add(shift)
	}
	r.policy.TargetProject, r.receipt.State, r.receipt.ConsumedAt = "successor", "consumed", new(base.Add(12*time.Minute))
	r.receipt.Transfer = &operations.BareMetalReclaimTransfer{TargetProject: "successor", OwnershipRevision: 3, OccurredAt: *r.receipt.ConsumedAt}
	for i := range f.admission {
		f.admission[i] = operations.BareMetalChangeAdmission{CredentialRevision: 3, OwnershipRevision: 2, IndependentlyApproved: true,
			DeploymentBoot: i == 0, Handoff: &operations.BareMetalChangeHandoff{ReclaimID: r.policy.Reclaim,
				RemoteIdentity: "redfish:" + boot.redfishChange().ServiceUUID + ":" + boot.Region, RequestedAt: r.receipt.RequestedAt}}
	}
	f.policy.RedfishHandoffs = []releaseRedfishHandoffPolicy{{
		Name: "handoff", DeploymentCase: "boot", ShutdownCase: "shutdown", ReclaimID: r.policy.Reclaim, TargetProject: "successor",
	}}
	return f
}

func (f *redfishHandoffFixture) server(t *testing.T, replaceSignature bool) *httptest.Server {
	t.Helper()
	f.records[2].RedfishPower = &releaseRedfishChangeArchive{
		Before: writeReclaimFixtureFile(t, f.root, "shutdown-before.json", marshalReclaimFixture(t, f.shutdownBefore)),
		After:  writeReclaimFixtureFile(t, f.root, "shutdown-after.json", marshalReclaimFixture(t, f.shutdownAfter)),
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/prefix/v1/tenants/lab/projects/compute/"
		route, matched := strings.CutPrefix(r.URL.Path, prefix)
		if !matched || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+releaseFixtureToken {
			t.Errorf("unexpected handoff request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var data any
		switch route {
		case "bare-metal/deployments/" + f.deployment.ID:
			data = f.deployment
		case "bare-metal/reclaims/" + f.reclaim.receipt.ID:
			data = f.reclaim.receipt
		default:
			data = f.operationResponse(route, r.URL)
		}
		if data == nil {
			t.Errorf("unexpected handoff route: %q", route)
			http.NotFound(w, r)
			return
		}
		w.Header().Set(models.BuildRevisionHeader, f.policy.Revision)
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil {
			t.Error(err)
		}
	}))
	f.reclaim.policy.APIBase = "https://" + server.Listener.Addr().String() + "/prefix"
	f.reclaim.writeMaterials(t, f.root)
	payload, signature, files := f.reclaim.signArchive(t, f.root)
	if replaceSignature {
		signature[0] ^= 1
	}
	f.files = releaseRedfishHandoffArchive{Name: "handoff", Policy: releaseArtifact{Path: "policy.json", SHA256: files.PolicySHA256},
		Evidence:  writeReclaimFixtureFile(t, f.root, "reclaim-evidence.json", payload),
		Signature: writeReclaimFixtureFile(t, f.root, "reclaim-signature", signature)}
	for i := range f.policy.RedfishHandoffs {
		f.policy.RedfishHandoffs[i].ReclaimPolicySHA256 = files.PolicySHA256
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func (f *redfishHandoffFixture) operationResponse(route string, u *url.URL) any {
	for i, entry := range f.records {
		c := f.policy.Cases[i]
		path := "operations/" + entry.Operation
		created := f.policy.From.Add([...]time.Duration{3 * time.Minute, time.Minute, 6 * time.Minute}[i])
		done := created.Add(time.Minute)
		reason := redfishChangeTransition(c.Action).terminalReason
		switch route {
		case path:
			op := operations.Operation{ID: entry.Operation, AssetID: entry.AssetID, ResourceKind: provider.BareMetal,
				Account: c.Account, Region: c.Region, Action: c.Action, Status: "succeeded", CreatedAt: created, UpdatedAt: &done, OutcomeReason: reason}
			if c.RedfishPXE != nil {
				op.BareMetalPXEAdmission = &f.admission[i]
			} else {
				op.BareMetalPowerAdmission = &f.admission[i]
			}
			if c.RedfishDeployment != nil {
				op.BareMetalDeployment = &operations.BareMetalDeploymentView{Deployment: &f.deployment}
			}
			return op
		case path + "/events":
			return f.events(i, entry.Operation, reason, created, done)
		case "operation-latency":
			query := (OperationLatencyGateCase{Account: c.Account, Region: c.Region, Action: c.Action}).
				Target(&url.URL{}, f.policy.From, f.policy.Until).RawQuery
			if u.RawQuery == query {
				totals := operations.LatencyTotals{Accepted: 1, Succeeded: 1}
				return operations.LatencyReport{From: f.policy.From, Until: f.policy.Until, AsOf: f.policy.Until,
					Scope:   operations.LatencyScope{Tenant: f.policy.Tenant, Project: f.policy.Project, Account: c.Account, Region: c.Region, Action: c.Action},
					Summary: totals, Providers: []operations.ProviderLatency{{Provider: c.Provider, LatencyTotals: totals}}}
			}
		}
	}
	return nil
}

func (f *redfishHandoffFixture) events(i int, operation, reason string, created, done time.Time) operations.EventPage {
	recorded := func(reason string) *operations.OperationEventPowerEvidence {
		return &operations.OperationEventPowerEvidence{OutcomeReason: reason, ProviderReceiptPresent: new(false)}
	}
	events := []operations.OperationEvent{
		{Status: "awaiting_approval", RecordedAt: created},
		{Status: "queued", RecordedAt: created.Add(2 * time.Second)},
		{Status: "applying", RecordedAt: created.Add(3 * time.Second), DispatchWorkerRevision: f.policy.Revision, PowerEvidence: recorded("dispatch_recorded")},
		{Status: "observing", RecordedAt: created.Add(4 * time.Second), PowerEvidence: recorded("provider_accepted")},
		{Status: "succeeded", RecordedAt: done, PowerEvidence: recorded(reason)},
	}
	first := [...]int64{11, 1, 21}[i]
	for i := range events {
		events[i].Sequence = first + int64(i)
		events[i].CursorFingerprint = events[i].CursorFingerprintFor(operation)
	}
	return operations.EventPage{Events: events, NextAfter: events[len(events)-1].Sequence}
}
