package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type instanceLifecycleFixture struct {
	releaseGateFixture
	ledger []operations.Operation
	pages  []operations.EventPage
}

func newInstanceLifecycleFixture(t *testing.T) instanceLifecycleFixture {
	t.Helper()
	f := instanceLifecycleFixture{releaseGateFixture: newReleaseGateFixture(t)}
	baseline := f.records[0]
	f.policy.Cases, f.records = nil, nil
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
	for i, vendor := range []struct{ name, region, version string }{
		{provider.TencentCVM, "ap-guangzhou", "2017-03-12"},
		{provider.AlibabaECS, "cn-hangzhou", "2014-05-26"},
		{provider.HuaweiECS, "cn-north-4", "v2.1"},
	} {
		plan := releaseInstanceLifecyclePolicy{Name: vendor.name, DataVolumeID: vendor.name + "-data"}
		for step, action := range []struct{ name, reason string }{
			{"create", "created_instance_observed"}, {"attach-volume", "volume_relationship_confirmed"},
			{"detach-volume", "volume_relationship_confirmed"}, {"stop", "desired_state_observed"},
			{"start", "desired_state_observed"}, {"reboot", "provider_reboot_confirmed"},
			{"stop", "desired_state_observed"}, {"delete", "provider_deletion_confirmed"},
		} {
			if vendor.name == provider.TencentCVM && action.name == "delete" {
				action.name, action.reason = "retire-instance", "instance_retirement_observed"
			}
			name := vendor.name + "-" + strconv.Itoa(step)
			c := operationReleaseCase{Name: name, Provider: vendor.name, Account: vendor.name + "-test", Region: vendor.region,
				ProviderAPIVersion: vendor.version, ExpectedStatus: "succeeded", ExpectedResourceKind: provider.Instance,
				Action: action.name, RequireReceiptLossReadback: step == 4}
			plan.Cases = append(plan.Cases, name)
			f.policy.Cases = append(f.policy.Cases, c)
			record := baseline
			record.Name, record.Operation, record.ProviderAPIVersion = name, "op-"+name, vendor.version
			record.AssetID, record.ProviderRequestID = vendor.name+"-instance", "receipt-"+name
			if c.RequireReceiptLossReadback {
				record.ProviderRequestID = ""
			}
			raw := []byte("provider evidence for " + name)
			record.RawResult = releaseArtifact{Path: name + ".txt", SHA256: releaseSHA256(raw)}
			writeReleaseFixture(t, f.root, record.RawResult.Path, raw)
			f.records = append(f.records, record)
			created := f.policy.From.Add(time.Duration(i*8+step+1) * time.Minute)
			completed := created.Add(3 * time.Second)
			op := operations.Operation{ID: record.Operation, AssetID: record.AssetID, Account: c.Account, Region: c.Region,
				ResourceKind: provider.Instance, VolumeID: lifecycleCaseVolume(c.Action, plan.DataVolumeID), Action: c.Action,
				Status: "succeeded", OutcomeReason: action.reason, ProviderRequestID: record.ProviderRequestID, CreatedAt: created, UpdatedAt: &completed}
			if c.Action == "retire-instance" {
				op.InstanceRetirementIntent = &operations.InstanceRetirementView{SystemDiskID: vendor.name + "-boot", DiskOwnershipRevision: 1}
			}
			f.ledger = append(f.ledger, op)
			seq := int64((i*8 + step + 1) * 10)
			events := []operations.OperationEvent{
				{Sequence: seq + 1, Status: "applying", RecordedAt: created.Add(time.Second), DispatchWorkerRevision: f.policy.Revision},
				{Sequence: seq + 2, Status: "observing", RecordedAt: created.Add(2 * time.Second)},
				{Sequence: seq + 3, Status: "succeeded", RecordedAt: completed},
			}
			if c.RequireReceiptLossReadback {
				for j, reason := range []string{"dispatch_recorded", "submission_outcome_unknown", "desired_state_observed"} {
					events[j].PowerEvidence = &operations.OperationEventPowerEvidence{OutcomeReason: reason, ProviderReceiptPresent: new(false)}
				}
			}
			for j := range events {
				events[j].CursorFingerprint = events[j].CursorFingerprintFor(op.ID)
			}
			f.pages = append(f.pages, operations.EventPage{Events: events, NextAfter: seq + 3})
		}
		f.policy.InstanceLifecycles = append(f.policy.InstanceLifecycles, plan)
	}
	return f
}

func (f instanceLifecycleFixture) server(t *testing.T) *httptest.Server {
	t.Helper()
	const prefix = "/prefix/v1/tenants/lab/projects/compute/"
	responses := make(map[string]any, 3*len(f.ledger))
	for i, op := range f.ledger {
		c := f.policy.Cases[i]
		target := (OperationLatencyGateCase{Account: c.Account, Region: c.Region, Action: c.Action}).Target(&url.URL{}, f.policy.From, f.policy.Until)
		totals := operations.LatencyTotals{Accepted: 1, Succeeded: 1}
		responses["operation-latency?"+target.RawQuery] = operations.LatencyReport{From: f.policy.From, Until: f.policy.Until, AsOf: f.policy.Until,
			Scope:   operations.LatencyScope{Tenant: f.policy.Tenant, Project: f.policy.Project, Account: c.Account, Region: c.Region, Action: c.Action},
			Summary: totals, Providers: []operations.ProviderLatency{{Provider: c.Provider, LatencyTotals: totals}}}
		responses["operations/"+op.ID] = op
		responses["operations/"+op.ID+"/events?after=0&limit=100"] = f.pages[i]
	}
	if f.rollout != nil {
		responses["operation-rollout"] = *f.rollout
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, ok := strings.CutPrefix(r.URL.RequestURI(), prefix)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+releaseFixtureToken || !ok || responses[route] == nil {
			t.Errorf("unexpected lifecycle API request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set(models.BuildRevisionHeader, f.policy.Revision)
		w.Header().Set("Content-Type", "application/json")
		data := responses[route]
		if route == "operation-rollout" && f.additionalRead != nil {
			data = f.additionalRead(r)
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}
