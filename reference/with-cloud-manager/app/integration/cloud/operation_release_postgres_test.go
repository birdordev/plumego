package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptancePriorityCloudReleaseEvidence(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
				t.Fatal(err)
			}
			fixture := target.fixture()
			seedPowerDrillData(t, db, fixture, target.parked)
			remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fixture.serve(t, w, r)
			}))
			defer remote.Close()
			endpoint, err := url.Parse(remote.URL)
			if err != nil {
				t.Fatal(err)
			}
			profile := pitrWorkerProfile(t, fixture)
			stop := startPITRWorker(t, db, profile, "dispatch", cloudFixtureTransport{endpoint, remote.Client().Transport})
			defer stop()
			api := pitrAPI(t, db)
			var from, until time.Time
			if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&from); err != nil {
				t.Fatal(err)
			}
			accepted := submitPITRPower(t, api, fixture, "start", "release-evidence")
			waitPITRDone(t, db, accepted.ID)
			stop()
			op, err := operations.NewStore(db).Get(ctx, pitrServiceToken, identity.Scope{Tenant: "tenant", Project: "project"}, accepted.ID)
			if err != nil || fixture.writes.Load() != 1 || op.Status != "succeeded" {
				t.Fatalf("fixture operation did not succeed once: %s %v", op.Status, err)
			}
			if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&until); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewTLSServer(api)
			defer server.Close()
			args, evidence := operationReleaseFixture(t, server.URL, target.provider, op, from, until, nil)
			var output bytes.Buffer
			verify := func(passed bool) {
				t.Helper()
				output.Reset()
				err := commands.RunOperationsClient(ctx, args, server.URL, pitrServiceToken,
					bytes.NewReader(evidence), &output, server.Client().Transport)
				var report struct {
					Passed bool `json:"passed"`
				}
				if json.Unmarshal(output.Bytes(), &report) != nil || report.Passed != passed || (err == nil) != passed {
					t.Fatalf("released=%t want=%t output=%s err=%v", report.Passed, passed, &output, err)
				}
			}
			verify(true)
			pitrExec(t, db, "UPDATE cmp_memberships SET active=false WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')")
			verify(false)
		})
	}
}

type capacityReleaseFixture struct {
	From, Until                        time.Time
	AssetWorkload, AssetReport         []byte
	AdmissionWorkload, AdmissionReport []byte
}

func operationReleaseFixture(t *testing.T, base, providerName string, op operations.Operation, from, until time.Time,
	capacity *capacityReleaseFixture,
) ([]string, []byte) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	marshal := func(value any) []byte {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	approved := map[string]any{"version": 1, "revision": strings.Repeat("a", 40), "environment": "tls-fixture",
		"tenant": "tenant", "project": "project", "api_base": base, "reviewer_public_key": hex.EncodeToString(public),
		"from": from.UTC(), "until": until.UTC(), "cases": []map[string]string{
			{"name": "start", "provider": providerName, "account": op.Account, "region": op.Region, "action": op.Action, "expected_status": op.Status},
		}}
	if capacity != nil {
		approved["capacity"] = map[string]any{"from": capacity.From, "until": capacity.Until,
			"asset_workload_sha256":     fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(capacity.AssetWorkload))),
			"admission_workload_sha256": fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(capacity.AdmissionWorkload)))}
	}
	policy := marshal(approved)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	artifact := func(name string, data []byte) map[string]string {
		t.Helper()
		write(name, data)
		return map[string]string{"path": name, "sha256": fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	bundle := map[string]any{"version": 1, "policy_sha256": fmt.Sprintf("%x", sha256.Sum256(policy)), "cases": []map[string]any{{
		"name": "start", "operation_id": op.ID, "asset_id": op.AssetID, "provider_request_id": op.ProviderRequestID,
		"provider_api_version": "fixture-v1", "load_profile": artifact("load.json", []byte(`{"requests":1}`)),
		"raw_result": artifact("result.json", marshal(op)), "rollback": artifact("rollback.json", []byte(`{"fixture":"no live resources"}`)),
		"failures": map[string]int{"cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0, "duplicate_effects": 0, "stale_writer_success": 0},
	}}}
	if capacity != nil {
		bundle["capacity"] = map[string]any{
			"asset_workload": artifact("asset-workload.json", capacity.AssetWorkload), "asset_report": artifact("asset-report.json", capacity.AssetReport),
			"admission_workload": artifact("admission-workload.json", capacity.AdmissionWorkload), "admission_report": artifact("admission-report.json", capacity.AdmissionReport),
		}
	}
	evidence := marshal(bundle)
	return []string{"verify-release", "tenant", "project", "--policy", write("policy.json", policy),
		"--artifacts", dir, "--signature", write("evidence.sig", ed25519.Sign(private, evidence))}, evidence
}
