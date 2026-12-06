package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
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
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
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
			worker, err := cloud.ConfiguredOperationWorkerStore(db, cloud.WorkerConfig{Mode: "dispatch"})
			if err != nil {
				t.Fatal(err)
			}
			stop := runPITRWorkerStore(t, worker.WithDispatchRevision(strings.Repeat("a", 40)), profile,
				cloudFixtureTransport{endpoint, remote.Client().Transport})
			defer stop()
			api := pitrAPI(t, db)
			setRollout := releaseRolloutEditor(t, api, target.provider, fixture.region)
			setRollout(`"0"`, "start")
			var from, until time.Time
			if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&from); err != nil {
				t.Fatal(err)
			}
			accepted := submitPITRPower(t, api, fixture, "start", "release-evidence")
			waitPITRDone(t, db, accepted.ID)
			stop()
			op, err := operations.NewStore(db).Get(ctx, pitrServiceToken, identity.Scope{Tenant: "tenant", Project: "project"}, accepted.ID)
			if err != nil || fixture.writes.Load() != 1 || op.Status != "succeeded" || op.RolloutBinding == nil ||
				op.RolloutBinding.Destination != (operations.RolloutVersion{PolicyRevision: 1, CredentialRevision: 1}) {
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
			args, evidence := operationReleaseFixture(t, server.URL, target.provider, op, from, until, operationReleaseFixtureOptions{})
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
			assertPriorityReleaseRollout(t, db, server, setRollout, target.provider, op, from, until)
			pitrExec(t, db, "UPDATE cmp_memberships SET active=false WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')")
			verify(false)
		})
	}
}

type capacityReleaseFixture struct {
	From, Until                        time.Time
	AssetWorkload, AssetReport         []byte
	AdmissionWorkload, AdmissionReport []byte
	AdmissionArchive                   []byte
	AdmissionArchiveSource             string
	WorkerLoss                         []byte
	WorkerLossPlans                    []map[string]any
	WorkerRevision                     string
	DispatchCohorts                    []map[string]any
	DispatchLog                        []byte
	RequireDispatchScopeCoverage       bool
	RequireDispatchScopeBinding        bool
	RequireDispatchControllerRevision  bool
	RequireDispatchExportOverlap       bool
	RequireDispatchProviderCoverage    bool
	RequireDispatchPeerClaimOverlap    bool
	RequireInventoryContinuity         bool
	RequireWorkloadAPIRevision         bool
	RequireExportPressure              bool
	RequireOperationTargetBinding      bool
	RequireOperationResourceBinding    bool
	RequireOperationProviderCoverage   bool
}

type workloadIsolationReleaseFixture struct {
	Revision                           string
	Manifest, DispatchLog, FaultResult []byte
}

type operationReleaseFixtureOptions struct {
	Capacity                   *capacityReleaseFixture
	ManagedRename              *operations.ManagedRenameEvidenceReport
	DatabaseBackup             *operations.ManagedBackupEvidenceReport
	DatabaseRecovery           *databaseRecoveryReleaseFixture
	CacheBackup                *operations.ManagedBackupEvidenceReport
	CacheRecovery              *cacheRecoveryReleaseFixture
	RequireRollout             bool
	RequireExactRollout        bool
	WorkloadIsolation          *workloadIsolationReleaseFixture
	Target                     *releaseTargetFixture
	AdditionalOperations       []releaseOperationFixture
	RequireReceiptLossReadback bool
}

type releaseOperationFixture struct {
	Provider  string
	Operation operations.Operation
}

type releaseTargetFixture struct {
	AssetID      string        `json:"asset_id"`
	ResourceKind provider.Kind `json:"resource_kind"`
	VolumeID     string        `json:"volume_id,omitempty"`
}

func verifyCollectedOperationRelease(t *testing.T, server *httptest.Server, vendor, token string, op operations.Operation,
	until time.Time, options operationReleaseFixtureOptions,
) {
	t.Helper()
	ctx := t.Context()
	args, draft, key := operationReleaseFixtureWithReviewKey(t, server.URL, vendor, op, op.CreatedAt, until, options)
	var prepared bytes.Buffer
	prepareArgs := append([]string{"prepare-release-evidence"}, args[1:len(args)-2]...)
	if err := commands.RunOperationsClient(ctx, prepareArgs, server.URL, token, bytes.NewReader(draft), &prepared,
		server.Client().Transport); err != nil {
		t.Fatalf("操作待签验收失败：%v", err)
	}
	if err := os.WriteFile(args[len(args)-1], ed25519.Sign(key, prepared.Bytes()), 0600); err != nil {
		t.Fatal(err)
	}
	var verified bytes.Buffer
	err := commands.RunOperationsClient(ctx, args, server.URL, token, &prepared, &verified, server.Client().Transport)
	var result struct {
		Passed bool `json:"passed"`
		Cases  []struct {
			RecoveryTimings *struct {
				Completion int64 `json:"dispatch_to_completion_ms"`
				Sample     int64 `json:"dispatch_to_target_sample_ms"`
			} `json:"recovery_timings"`
		} `json:"cases"`
	}
	if json.Unmarshal(verified.Bytes(), &result) != nil || err != nil || !result.Passed {
		t.Fatalf("操作签名验收失败：%s %v", &verified, err)
	}
	if options.DatabaseRecovery != nil || options.CacheRecovery != nil {
		if len(result.Cases) != 1 {
			t.Fatalf("恢复用例数量为 %d，期望 1", len(result.Cases))
		}
		timings := result.Cases[0].RecoveryTimings
		if timings == nil || timings.Completion < 0 || timings.Sample < timings.Completion {
			t.Fatalf("恢复耗时缺失或顺序无效：%+v", timings)
		}
	}
}

func operationReleaseFixture(t *testing.T, base, providerName string, op operations.Operation, from, until time.Time,
	options operationReleaseFixtureOptions,
) ([]string, []byte) {
	t.Helper()
	args, evidence, _ := operationReleaseFixtureWithReviewKey(t, base, providerName, op, from, until, options)
	return args, evidence
}

func operationReleaseFixtureWithReviewKey(t *testing.T, base, providerName string, op operations.Operation, from, until time.Time,
	options operationReleaseFixtureOptions,
) ([]string, []byte, ed25519.PrivateKey) {
	t.Helper()
	providerAPIVersion := "fixture-v1"
	if options.WorkloadIsolation != nil {
		providerAPIVersion = workloadIsolationKubernetesVersion
	}
	if options.ManagedRename != nil {
		providerAPIVersion = options.ManagedRename.ProviderAPIVersion
	}
	if options.DatabaseBackup != nil {
		providerAPIVersion = options.DatabaseBackup.ProviderAPIVersion
	}
	if options.DatabaseRecovery != nil {
		providerAPIVersion = options.DatabaseRecovery.Control.ProviderAPIVersion
	}
	if options.CacheBackup != nil {
		providerAPIVersion = options.CacheBackup.ProviderAPIVersion
	}
	if options.CacheRecovery != nil {
		providerAPIVersion = options.CacheRecovery.Control.ProviderAPIVersion
	}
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
	newApprovedCase := func(name, providerName string, op operations.Operation) map[string]any {
		return map[string]any{"name": name, "provider": providerName, "account": op.Account, "region": op.Region,
			"action": op.Action, "expected_status": op.Status, "provider_api_version": providerAPIVersion}
	}
	approvedCase := newApprovedCase("start", providerName, op)
	if options.Target != nil {
		approvedCase["target"] = options.Target
	}
	if options.ManagedRename != nil {
		approvedCase["target"] = releaseTargetFixture{AssetID: op.AssetID, ResourceKind: op.ResourceKind}
		receipt := "native"
		if op.ProviderRequestID == "" {
			receipt = "absent"
		}
		field := "database_rename"
		if op.ResourceKind == provider.CacheInstance {
			field = "cache_rename"
		}
		intent := options.ManagedRename.RenameIntent(op.ResourceKind)
		if intent == nil {
			t.Fatal("改名证据缺少对应的资源意图")
		}
		approvedCase[field] = struct {
			operations.ManagedRenameView
			Receipt string `json:"receipt"`
		}{*intent, receipt}
	}
	if options.DatabaseBackup != nil {
		approvedCase["target"] = releaseTargetFixture{AssetID: op.AssetID, ResourceKind: op.ResourceKind}
		receipt := "native"
		if op.ProviderRequestID == "" {
			receipt = "absent"
		}
		approvedCase["database_backup"] = struct {
			operations.DatabaseBackupEvidenceIntent
			Receipt string `json:"receipt"`
		}{*options.DatabaseBackup.DatabaseBackup, receipt}
	}
	if options.DatabaseRecovery != nil {
		approvedCase["target"] = releaseTargetFixture{AssetID: op.AssetID, ResourceKind: op.ResourceKind}
		receipt := "native"
		if op.ProviderRequestID == "" {
			receipt = "absent"
		}
		approvedCase["database_recovery"] = struct {
			operations.DatabaseRecoveryEvidenceIntent
			Receipt string         `json:"receipt"`
			Data    map[string]any `json:"data"`
		}{options.DatabaseRecovery.Control.Intent, receipt,
			map[string]any{"plan": options.DatabaseRecovery.Plan, "witness_public_key": options.DatabaseRecovery.Witness,
				"max_dispatch_to_completion_ms": (5 * time.Minute).Milliseconds(), "max_dispatch_to_target_sample_ms": (5 * time.Minute).Milliseconds()}}
	}
	if options.CacheBackup != nil {
		approvedCase["target"] = releaseTargetFixture{AssetID: op.AssetID, ResourceKind: op.ResourceKind}
		receipt := "native"
		if op.ProviderRequestID == "" {
			receipt = "absent"
		}
		approvedCase["cache_backup"] = struct {
			operations.CacheBackupEvidenceIntent
			Receipt string `json:"receipt"`
		}{*options.CacheBackup.CacheBackup, receipt}
	}
	if options.CacheRecovery != nil {
		approvedCase["target"] = releaseTargetFixture{AssetID: op.AssetID, ResourceKind: op.ResourceKind}
		receipt := "native"
		if op.ProviderRequestID == "" {
			receipt = "absent"
		}
		approvedCase["cache_recovery"] = struct {
			operations.CacheRecoveryEvidenceIntent
			Receipt string         `json:"receipt"`
			Data    map[string]any `json:"data"`
		}{options.CacheRecovery.Control.Intent, receipt,
			map[string]any{"plan": options.CacheRecovery.Plan, "witness_public_key": options.CacheRecovery.Witness,
				"max_dispatch_to_completion_ms": (5 * time.Minute).Milliseconds(), "max_dispatch_to_target_sample_ms": (5 * time.Minute).Milliseconds()}}
	}
	if options.RequireReceiptLossReadback {
		approvedCase["require_receipt_loss_readback"] = true
	}
	if intent := op.WorkloadScaleIntent; intent != nil {
		workload := map[string]any{"cluster_id": op.AssetID, "uid": intent.UID, "namespace": intent.Namespace,
			"kind": intent.Kind, "name": intent.Name, "current_replicas": intent.Current, "replicas": intent.Desired}
		if isolation := options.WorkloadIsolation; isolation != nil {
			workload["isolation_manifest_sha256"] = fmt.Sprintf("%x", sha256.Sum256(isolation.Manifest))
		}
		approvedCase["workload_scale"] = workload
	}
	approvedCases := []map[string]any{approvedCase}
	for _, extra := range options.AdditionalOperations {
		approvedCases = append(approvedCases, newApprovedCase("start-"+extra.Provider, extra.Provider, extra.Operation))
	}
	approved := map[string]any{"version": 1, "revision": strings.Repeat("a", 40), "environment": "tls-fixture",
		"tenant": "tenant", "project": "project", "api_base": base, "reviewer_public_key": hex.EncodeToString(public),
		"from": from.UTC(), "until": until.UTC(), "cases": approvedCases}
	if options.RequireRollout {
		approved["require_api_revision"], approved["require_rollout_coverage"] = true, true
	}
	if options.RequireExactRollout {
		approved["require_exact_rollout_coverage"], approved["require_worker_revision"] = true, true
	}
	if options.ManagedRename != nil || options.DatabaseBackup != nil || options.CacheBackup != nil || options.DatabaseRecovery != nil || options.CacheRecovery != nil {
		approved["require_api_revision"], approved["require_worker_revision"] = true, true
	}
	if options.WorkloadIsolation != nil {
		approved["revision"] = options.WorkloadIsolation.Revision
		approved["require_api_revision"], approved["require_workload_isolation"] = true, true
	}
	capacity := options.Capacity
	if capacity != nil {
		checks := map[string]any{"from": capacity.From, "until": capacity.Until,
			"asset_workload_sha256":     fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(capacity.AssetWorkload))),
			"admission_workload_sha256": fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(capacity.AdmissionWorkload)))}
		if capacity.DispatchCohorts != nil {
			dispatch := map[string]any{"cohorts": capacity.DispatchCohorts,
				"require_scope_coverage": capacity.RequireDispatchScopeCoverage, "require_controller_revision": capacity.RequireDispatchControllerRevision,
				"require_scope_binding": capacity.RequireDispatchScopeBinding, "require_export_overlap": capacity.RequireDispatchExportOverlap}
			if capacity.RequireDispatchProviderCoverage {
				dispatch["require_export_provider_coverage"] = true
			}
			if capacity.RequireDispatchPeerClaimOverlap {
				dispatch["require_peer_claim_overlap"] = true
			}
			checks["inventory_dispatch"] = dispatch
		}
		if capacity.RequireInventoryContinuity {
			checks["require_inventory_continuity"] = true
			approved["require_api_revision"] = true
		}
		if capacity.RequireWorkloadAPIRevision {
			checks["require_workload_api_revision"] = true
			approved["require_api_revision"] = true
		}
		if capacity.RequireExportPressure {
			checks["require_export_pressure"] = true
		}
		if capacity.RequireOperationTargetBinding {
			checks["require_operation_target_binding"] = true
			approved["require_api_revision"] = true
		}
		if capacity.RequireOperationResourceBinding {
			checks["require_operation_resource_binding"] = true
			approved["require_api_revision"] = true
		}
		if capacity.RequireOperationProviderCoverage {
			checks["require_operation_provider_coverage"] = true
		}
		if capacity.AdmissionArchiveSource != "" {
			checks["admission_archive"] = map[string]string{"source": capacity.AdmissionArchiveSource}
		}
		if capacity.WorkerLossPlans != nil {
			checks["worker_loss"] = capacity.WorkerLossPlans
		}
		approved["capacity"] = checks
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
	load := artifact("load.json", []byte(`{"requests":1}`))
	rollback := artifact("rollback.json", []byte(`{"fixture":"no live resources"}`))
	newSignedCase := func(name, path string, op operations.Operation) map[string]any {
		return map[string]any{
			"name": name, "operation_id": op.ID, "asset_id": op.AssetID, "provider_request_id": op.ProviderRequestID,
			"provider_api_version": providerAPIVersion, "load_profile": load,
			"raw_result": artifact(path, marshal(op)), "rollback": rollback,
			"failures": map[string]int{"cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0, "duplicate_effects": 0, "stale_writer_success": 0},
		}
	}
	signedCase := newSignedCase("start", "result.json", op)
	if options.ManagedRename != nil {
		signedCase["raw_result"] = artifact("managed-rename.json", marshal(options.ManagedRename))
	}
	if options.DatabaseBackup != nil {
		signedCase["raw_result"] = artifact("database-backup.json", marshal(options.DatabaseBackup))
	}
	if options.DatabaseRecovery != nil {
		signedCase["raw_result"] = artifact("database-recovery.json", options.DatabaseRecovery.Raw)
		signedCase["database_recovery_data"] = map[string]any{
			"evidence":  artifact("database-recovery-data.json", options.DatabaseRecovery.Evidence),
			"signature": artifact("database-recovery-data.sig", options.DatabaseRecovery.Signed),
		}
	}
	if options.CacheRecovery != nil {
		signedCase["raw_result"] = artifact("cache-recovery.json", options.CacheRecovery.Raw)
		signedCase["cache_recovery_data"] = map[string]any{
			"evidence":  artifact("cache-recovery-data.json", options.CacheRecovery.Evidence),
			"signature": artifact("cache-recovery-data.sig", options.CacheRecovery.Signed),
		}
	}
	if options.CacheBackup != nil {
		signedCase["raw_result"] = artifact("cache-backup.json", marshal(options.CacheBackup))
	}
	if isolation := options.WorkloadIsolation; isolation != nil {
		signedCase["workload_isolation"] = map[string]any{
			"manifest":     artifact("isolation-manifest.json", isolation.Manifest),
			"dispatch_log": artifact("isolation-dispatch.ndjson", isolation.DispatchLog),
			"fault_result": artifact("isolation-fault.json", isolation.FaultResult),
		}
	}
	signedCases := []map[string]any{signedCase}
	for _, extra := range options.AdditionalOperations {
		name := "start-" + extra.Provider
		signedCases = append(signedCases, newSignedCase(name, name+".json", extra.Operation))
	}
	bundle := map[string]any{"version": 1, "policy_sha256": fmt.Sprintf("%x", sha256.Sum256(policy)), "cases": signedCases}
	if capacity != nil {
		files := map[string]any{
			"asset_workload": artifact("asset-workload.json", capacity.AssetWorkload), "asset_report": artifact("asset-report.json", capacity.AssetReport),
			"admission_workload": artifact("admission-workload.json", capacity.AdmissionWorkload), "admission_report": artifact("admission-report.json", capacity.AdmissionReport),
		}
		if capacity.DispatchLog != nil {
			files["inventory_dispatch_log"] = artifact("dispatch.ndjson", capacity.DispatchLog)
		}
		if capacity.AdmissionArchive != nil {
			files["admission_archive"] = artifact("admission-archive.json", capacity.AdmissionArchive)
		}
		if capacity.WorkerLoss != nil {
			files["worker_loss"] = artifact("worker-loss.json", capacity.WorkerLoss)
		}
		bundle["capacity"] = files
	}
	evidence := marshal(bundle)
	return []string{"verify-release", "tenant", "project", "--policy", write("policy.json", policy),
		"--artifacts", dir, "--signature", write("evidence.sig", ed25519.Sign(private, evidence))}, evidence, private
}

func assertPriorityReleaseRollout(t *testing.T, db *sql.DB, server *httptest.Server, set func(string, ...string),
	provider string, op operations.Operation, from, until time.Time) {
	t.Helper()
	args, evidence := operationReleaseFixture(t, server.URL, provider, op, from, until, operationReleaseFixtureOptions{RequireRollout: true})
	exactArgs, exactEvidence := operationReleaseFixture(t, server.URL, provider, op, from, until,
		operationReleaseFixtureOptions{RequireRollout: true, RequireExactRollout: true})
	check := func(args []string, evidence []byte, issue string, enabled int, exact bool) {
		t.Helper()
		var output bytes.Buffer
		err := commands.RunOperationsClient(t.Context(), args, server.URL, pitrServiceToken, bytes.NewReader(evidence), &output, server.Client().Transport)
		var report struct {
			Rollout struct {
				Enabled int  `json:"enabled_rules"`
				Passed  bool `json:"passed"`
				Exact   bool `json:"exact_rules_required"`
			} `json:"rollout_coverage"`
			Passed bool `json:"passed"`
		}
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || (err == nil) != (issue == "") ||
			report.Passed != (issue == "") || report.Rollout.Passed != (issue == "") || report.Rollout.Enabled != enabled ||
			report.Rollout.Exact != exact || !strings.Contains(output.String(), issue) {
			t.Fatalf("rollout coverage expected %q with %d enabled: %s %v", issue, enabled, &output, err)
		}
	}
	check(args, evidence, "", 1, false)
	check(exactArgs, exactEvidence, "", 1, true)
	pitrExec(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
		WHERE (tenant_id,account_id)=('tenant',$1)`, op.Account)
	check(args, evidence, "rollout_revision_unverified", 1, false)
	check(exactArgs, exactEvidence, "rollout_revision_unverified", 1, true)
	set(`"1"`, "start", "stop")
	check(args, evidence, "rollout_scope_unverified", 2, false)
	set(`"2"`)
	check(args, evidence, "", 0, false)
	check(exactArgs, exactEvidence, "rollout_rule_not_enabled", 0, true)
}

func releaseRolloutEditor(t *testing.T, api http.Handler, account, region string) func(string, ...string) {
	t.Helper()
	path := rolloutProject + "/cloud-accounts/" + account + "/operation-rollout"
	return func(version string, actions ...string) {
		t.Helper()
		rules := make([]operations.RolloutRule, 0, len(actions))
		for _, action := range actions {
			rules = append(rules, operations.RolloutRule{Region: region, Action: action})
		}
		body, err := json.Marshal(map[string]any{"rules": rules})
		if err != nil {
			t.Fatal(err)
		}
		scheduleResponse(t, api, http.MethodPut, path, rolloutAuditToken, version, string(body), http.StatusOK)
	}
}
