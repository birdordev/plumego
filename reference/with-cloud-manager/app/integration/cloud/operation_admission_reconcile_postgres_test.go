package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/operations"
)

func TestAcceptancePriorityCloudAdmissionReconciliation(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
				t.Fatal(err)
			}
			fixture := target.fixture()
			seedPowerDrillData(t, db, fixture, target.parked)
			const third = "fixture-reconciliation-third"
			pitrExec(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
				SELECT scope_id,$1,$1,'stopped',1 FROM cmp_inventory_scopes`, third)
			app := pitrAPI(t, db)
			var posts, reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					reads.Add(1)
					app.ServeHTTP(w, r)
					return
				}
				posts.Add(1)
				if r.Header.Get("Idempotency-Key") != "never-admitted" {
					res := httptest.NewRecorder()
					app.ServeHTTP(res, r)
					if res.Code != http.StatusAccepted {
						t.Errorf("expected committed operation before disconnect, got %d", res.Code)
					}
				}
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				if err := conn.Close(); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			item := func(asset string) operations.Input {
				return operations.Input{Account: target.provider, Region: fixture.region, AssetID: asset, Action: "start"}
			}
			start := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
			manifest := map[string]any{
				"api_base": server.URL, "tenant": "tenant", "project": "project", "start_at": start,
				"duration_seconds": 1, "requests_per_second": 3, "workers": 2,
				"cases": []map[string]any{{"name": "fault", "maximum_p95_ms": 5000}},
				"requests": []map[string]any{
					{"case": "fault", "command": "submit", "idempotency_key": "lost-single", "if_match": 1,
						"body": item(fixture.instance), "expected_operations": []operations.Input{item(fixture.instance)}},
					{"case": "fault", "command": "submit-batch", "idempotency_key": "lost-batch",
						"body":                operations.BatchInput{Items: []operations.BatchItem{{Input: item(target.parked), Revision: 1}, {Input: item(third), Revision: 1}}},
						"expected_operations": []operations.Input{item(target.parked), item(third)}},
					{"case": "fault", "command": "submit", "idempotency_key": "never-admitted", "if_match": 1,
						"body": item(fixture.instance), "expected_operations": []operations.Input{item(fixture.instance)}},
				},
			}
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "workload.json")
			if err := os.WriteFile(file, data, 0600); err != nil {
				t.Fatal(err)
			}
			var client, output bytes.Buffer
			err = commands.RunOperationsClient(ctx, []string{"measure-admission", "tenant", "project"}, server.URL, pitrServiceToken,
				bytes.NewReader(data), &client, nil)
			if err == nil || posts.Load() != 3 || reads.Load() != 0 || client.Len() == 0 {
				t.Fatalf("failed to capture client-side loss: posts=%d reads=%d error=%v report=%s", posts.Load(), reads.Load(), err, &client)
			}
			err = commands.RunOperationsClient(ctx, []string{"reconcile-admission", "tenant", "project", "--workload", file}, server.URL,
				pitrServiceToken, bytes.NewReader(client.Bytes()), &output, nil)
			var result struct {
				Unresolved int
				Findings   []struct {
					Index      int
					State      string
					Original   string `json:"original_state"`
					Batch      string `json:"batch_id"`
					Operations []operations.Operation
				}
			}
			if decode := json.Unmarshal(output.Bytes(), &result); decode != nil || err == nil || result.Unresolved != 1 ||
				len(result.Findings) != 3 || posts.Load() != 3 || reads.Load() != 4 || strings.Contains(output.String(), "lost-batch") {
				t.Fatalf("unexpected reconciliation: posts=%d reads=%d error=%v decode=%v report=%s", posts.Load(), reads.Load(), err, decode, &output)
			}
			one, batch, missing := result.Findings[0], result.Findings[1], result.Findings[2]
			if one.Index != 1 || one.Original != "unknown" || one.State != "committed_visible" || len(one.Operations) != 1 ||
				one.Operations[0].AssetID != fixture.instance || one.Operations[0].Account != target.provider ||
				batch.Index != 2 || batch.State != "committed_visible" || batch.Batch == "" || len(batch.Operations) != 2 ||
				batch.Operations[0].AssetID != target.parked || batch.Operations[1].AssetID != third ||
				missing.Index != 3 || missing.State != "not_visible" || len(missing.Operations) != 0 {
				t.Fatalf("incorrect recovery or missing evidence: %s", &output)
			}
			var count int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_operation_tasks`).Scan(&count); err != nil || count != 3 {
				t.Fatalf("reconciliation changed task count: %d error=%v", count, err)
			}
		})
	}
}
