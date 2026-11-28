package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceAssetCapacityWithOperationWindows(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	store := inventory.NewStore(db)
	scopes := capacityInventoryFixtureScopes()
	cohorts := make([]commands.OperationLatencyGateCase, 0, len(scopes))
	for _, scope := range scopes {
		key := inventory.Key{Tenant: "lab", Account: scope.Account, Region: scope.Region, Kind: provider.Kind(scope.Kind)}
		finishFreshnessScan(t, store, startFreshnessScan(t, store, key))
		cohort := latencyGateFixtureCase(scope.Account, scope.Provider)
		cohort.Region, cohort.MinimumAccepted, cohort.MinimumSuccessBPS = scope.Region, 1, 10000
		cohorts = append(cohorts, cohort)
	}
	execFreshness(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'capacity-instance','capacity-sentinel','running',generation
		FROM cmp_inventory_scopes WHERE tenant_id='lab' AND kind='instance'`)
	start := time.Now().UTC().Add(2 * time.Second).Truncate(time.Microsecond)
	execFreshness(t, db, `INSERT INTO cmp_instance_operations (operation_id,tenant_id,project_id,principal_id,account_id,region,
		resource_kind,scope_id,external_id,action,status,idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision,created_at)
		SELECT s.account_id||'-'||f.label,s.tenant_id,'compute','viewer',s.account_id,s.region,'instance',s.scope_id,i.external_id,'start',
		f.status,s.account_id||'-'||f.label,decode(repeat('00',32),'hex'),1,1,1,$1::timestamptz+f.offset_time
		FROM cmp_inventory_scopes AS s JOIN cmp_inventory_objects AS i USING (scope_id)
		CROSS JOIN (VALUES ('early','failed',interval '-1 microsecond'),('measured','succeeded',interval '0 seconds'),
			('upper','failed',interval '1 second')) AS f(label,status,offset_time)
		WHERE s.tenant_id='lab' AND i.external_id='capacity-instance'`, start)
	execFreshness(t, db, `INSERT INTO cmp_operation_tasks(id,topic,tenant_id,payload,priority,status,attempts,max_attempts,
		available_at,created_at,updated_at,first_lease_at)
		SELECT operation_id,'cmp.instance.v1',tenant_id,convert_to('fixture','UTF8'),0,'done',1,8,
		created_at,created_at,created_at,created_at+interval '20 milliseconds'
		FROM cmp_instance_operations WHERE tenant_id='lab' AND status='succeeded';
		INSERT INTO cmp_instance_operation_events(operation_id,status,recorded_at)
		SELECT operation_id,step.status,created_at+step.delay FROM cmp_instance_operations
		CROSS JOIN (VALUES ('applying',interval '30 milliseconds'),('succeeded',interval '110 milliseconds')) AS step(status,delay)
		WHERE tenant_id='lab' AND cmp_instance_operations.status='succeeded'`)
	count := 1
	manifest, err := json.Marshal(commands.AssetCapacityManifest{Tenant: "lab", Project: "compute", Workers: 4, Rate: 20,
		DurationSeconds: 1, MaxP95MS: 250,
		Cases:      []commands.AssetCapacityQueryCase{{Name: "instance", Kind: provider.Instance, Account: "tc", Limit: 5, ExpectedItems: &count}},
		Inventory:  &commands.AssetCapacityInventoryManifest{IntervalSeconds: 1, Scopes: scopes},
		Operations: &commands.AssetCapacityOperationsManifest{StartAt: start, Cases: cohorts}})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("qualification used method %s", r.Method)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	err = commands.RunGovernanceClient(t.Context(), []string{"asset-capacity", "lab", "compute"}, server.URL, freshnessToken,
		bytes.NewReader(manifest), &output, server.Client().Transport)
	var report commands.AssetCapacityEvidence
	if decodeErr := json.Unmarshal(output.Bytes(), &report); err != nil || decodeErr != nil || !report.ThresholdMet ||
		report.Operations == nil || !report.Operations.ThresholdMet || report.Inventory == nil || !report.Inventory.ThresholdMet ||
		len(report.Operations.Cases) != 3 || report.Cases[0].Succeeded != 20 {
		t.Fatalf("mixed qualification did not pass: %s %v %v", output.String(), err, decodeErr)
	}
	for _, result := range report.Operations.Cases {
		observed := result.Observed
		if !result.Passed || observed == nil || observed.Accepted != 1 || observed.Succeeded != 1 ||
			observed.QueueWait.P95MS == nil || *observed.QueueWait.P95MS != 20 ||
			observed.Convergence.P95MS == nil || *observed.Convergence.P95MS != 80 {
			t.Fatalf("operation cohort did not honor both window boundaries: %+v", result)
		}
	}
	rounds := report.Inventory.Rounds
	if !rounds[0].FinishedAt.Before(start) || rounds[1].StartedAt.Before(start) || rounds[len(rounds)-1].StartedAt.Before(report.Operations.Until) {
		t.Fatalf("inventory sampling did not bracket the operation cohort: %+v", rounds)
	}
}
