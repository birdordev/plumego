package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptancePriorityCloudAdmissionWorkload(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
				t.Fatal(err)
			}
			fixture := target.fixture()
			seedPowerDrillData(t, db, fixture, target.parked)
			const third = "fixture-admission-third"
			pitrExec(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
				SELECT scope_id,$1,'additional-batch-instance','stopped',1 FROM cmp_inventory_scopes`, third)
			api := httptest.NewTLSServer(pitrAPI(t, db))
			t.Cleanup(api.Close)
			start := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
			item := func(asset string) operations.Input {
				return operations.Input{Account: target.provider, Region: fixture.region, AssetID: asset, Action: "start"}
			}
			manifest := map[string]any{
				"api_base": api.URL, "tenant": "tenant", "project": "project", "start_at": start,
				"duration_seconds": 1, "requests_per_second": 2, "workers": 2,
				"cases": []map[string]any{{"name": "single", "maximum_p95_ms": 5000}, {"name": "batch", "maximum_p95_ms": 5000}},
				"requests": []map[string]any{
					{"case": "single", "command": "submit", "idempotency_key": "qualification-one", "if_match": 1,
						"body": item(fixture.instance), "expected_operations": []operations.Input{item(fixture.instance)}},
					{"case": "batch", "command": "submit-batch", "idempotency_key": "qualification-batch",
						"body":                operations.BatchInput{Items: []operations.BatchItem{{Input: item(target.parked), Revision: 1}, {Input: item(third), Revision: 1}}},
						"expected_operations": []operations.Input{item(target.parked), item(third)}},
				},
			}
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			err = commands.RunOperationsClient(ctx, []string{"measure-admission", "tenant", "project"}, api.URL, pitrServiceToken,
				bytes.NewReader(data), &output, api.Client().Transport)
			var report struct {
				ThresholdMet bool `json:"threshold_met"`
				Samples      []struct {
					State        string   `json:"state"`
					BatchID      string   `json:"batch_id"`
					OperationIDs []string `json:"operation_ids"`
					RoundTripMS  float64  `json:"http_round_trip_ms"`
				} `json:"samples"`
			}
			if decodeErr := json.Unmarshal(output.Bytes(), &report); err != nil || decodeErr != nil || !report.ThresholdMet ||
				len(report.Samples) != 2 || strings.Contains(output.String(), pitrServiceToken) || strings.Contains(output.String(), "qualification-batch") {
				t.Fatalf("admission workload did not qualify: output=%s err=%v decode=%v", &output, err, decodeErr)
			}
			scope := identity.Scope{Tenant: "tenant", Project: "project"}
			assets := [][]string{{fixture.instance}, {target.parked, third}}
			for i, sample := range report.Samples {
				if sample.State != "accepted" || sample.RoundTripMS <= 0 || len(sample.OperationIDs) != len(assets[i]) || (sample.BatchID == "") != (i == 0) {
					t.Fatalf("sample did not retain the requested receipt: %+v", sample)
				}
				for j, id := range sample.OperationIDs {
					op, err := operations.NewStore(db).Get(ctx, pitrServiceToken, scope, id)
					if err != nil || op.AssetID != assets[i][j] || op.Account != target.provider || op.Status != "queued" {
						t.Fatalf("unexpected durable receipt: %+v %v", op, err)
					}
				}
			}
			var queued int
			if err := db.QueryRowContext(ctx, "SELECT count(*) FROM cmp_operation_tasks WHERE tenant_id='tenant' AND status='queued'").Scan(&queued); err != nil || queued != 3 {
				t.Fatalf("expected three durable queue entries: count=%d err=%v", queued, err)
			}
			cohort, err := operations.NewStore(db).Latency(ctx, pitrServiceToken, scope, operations.LatencyFilter{
				BacklogFilter: operations.BacklogFilter{Account: target.provider, Region: fixture.region},
				Action:        "start", From: start, Until: start.Add(time.Second),
			})
			if err != nil || cohort.Summary.Accepted != 3 || cohort.Summary.Enqueued != 3 || cohort.Summary.Pending != 3 ||
				cohort.Summary.QueueWait.Samples != 0 || cohort.Summary.Convergence.Samples != 0 {
				t.Fatalf("admission and convergence evidence did not stay independent in the same window: %+v %v", cohort, err)
			}
		})
	}
}
