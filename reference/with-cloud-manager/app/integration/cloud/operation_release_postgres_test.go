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
	"with-cloud-manager/app/models"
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
			seedRolloutAuditReader(t, db)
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
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(models.BuildRevisionHeader, strings.Repeat("a", 40))
				api.ServeHTTP(w, r)
			}))
			defer server.Close()
			args, evidence := operationReleaseFixture(t, server.URL, target.provider, op, from, until, nil, false)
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
			assertPriorityReleaseRollout(t, server, api, target.provider, op, from, until)
			pitrExec(t, db, "UPDATE cmp_memberships SET active=false WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')")
			verify(false)
		})
	}
}

type capacityReleaseFixture struct {
	From, Until                        time.Time
	AssetWorkload, AssetReport         []byte
	AdmissionWorkload, AdmissionReport []byte
	WorkerRevision                     string
}

func operationReleaseFixture(t *testing.T, base, providerName string, op operations.Operation, from, until time.Time,
	capacity *capacityReleaseFixture, requireRollout bool,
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
	if requireRollout {
		approved["require_api_revision"], approved["require_rollout_coverage"] = true, true
	}
	if capacity != nil {
		approved["capacity"] = map[string]any{"from": capacity.From, "until": capacity.Until,
			"asset_workload_sha256":     fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(capacity.AssetWorkload))),
			"admission_workload_sha256": fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(capacity.AdmissionWorkload)))}
		if capacity.WorkerRevision != "" {
			approved["revision"] = capacity.WorkerRevision
			approved["require_api_revision"], approved["require_worker_revision"] = true, true
		}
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

func assertPriorityReleaseRollout(t *testing.T, server *httptest.Server, api http.Handler, provider string, op operations.Operation, from, until time.Time) {
	t.Helper()
	args, evidence := operationReleaseFixture(t, server.URL, provider, op, from, until, nil, true)
	check := func(issue string, enabled int) {
		t.Helper()
		var output bytes.Buffer
		err := commands.RunOperationsClient(t.Context(), args, server.URL, pitrServiceToken, bytes.NewReader(evidence), &output, server.Client().Transport)
		var report struct {
			Rollout struct {
				Enabled int  `json:"enabled_rules"`
				Passed  bool `json:"passed"`
			} `json:"rollout_coverage"`
			Passed bool `json:"passed"`
		}
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || (err == nil) != (issue == "") ||
			report.Passed != (issue == "") || report.Rollout.Passed != (issue == "") || report.Rollout.Enabled != enabled ||
			!strings.Contains(output.String(), issue) {
			t.Fatalf("rollout coverage expected %q with %d enabled: %s %v", issue, enabled, &output, err)
		}
	}
	check("rollout_allowlist_missing", 0)
	path := rolloutProject + "/cloud-accounts/" + op.Account + "/operation-rollout"
	set := func(version string, actions ...string) {
		t.Helper()
		rules := make([]operations.RolloutRule, 0, len(actions))
		for _, action := range actions {
			rules = append(rules, operations.RolloutRule{Region: op.Region, Action: action})
		}
		body, err := json.Marshal(map[string]any{"rules": rules})
		if err != nil {
			t.Fatal(err)
		}
		scheduleResponse(t, api, http.MethodPut, path, rolloutAuditToken, version, string(body), http.StatusOK)
	}
	set(`"0"`, "start")
	check("", 1)
	set(`"1"`, "start", "stop")
	check("rollout_scope_unverified", 2)
	set(`"2"`)
	check("", 0)
}
