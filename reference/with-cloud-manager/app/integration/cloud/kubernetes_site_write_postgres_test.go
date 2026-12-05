package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

const siteWriteAccountPath = projectBudgetRoot + "/cloud-accounts/" + localKubeAccount
const siteRolloutPath = siteWriteAccountPath + "/operation-rollout"
const siteReviewerToken = "site-fixture-independent-workload-reviewer"
const siteWorkloadGitVersion = "v1.31.4+k3s1"

type siteWriteFixture struct {
	db         *sql.DB
	api        http.Handler
	manifest   string
	writerPath string
	snapshot   string
	version    string
}

func TestAcceptanceKubernetesSiteWorkloadWrites(t *testing.T) {
	t.Run("scale", testSiteWorkloadScale)
	t.Run("restart", testSiteWorkloadRestart)
}

func testSiteWorkloadScale(t *testing.T) {
	const path = projectBudgetRoot + "/kubernetes-workloads/scale"
	scaler := &scaleFixture{}
	scaler.mode.Store(scaleFixtureLoseReceipt)
	convergence := &convergenceFixture{scale: scaler}
	var versionReads, upgradeAt atomic.Int32
	collector := &workloadFixture{mutation: func(w http.ResponseWriter, r *http.Request) bool {
		return scaler.serve(t, w, r) || convergence.serve(t, w, r)
	}, siteVersion: func(*http.Request) string {
		at := upgradeAt.Load()
		if at != 0 && versionReads.Add(1) >= at {
			return "v1.31.4+k3s2"
		}
		return siteWorkloadGitVersion
	}}
	site := prepareSiteWorkloadWriter(t, collector, "scale")
	input := operations.WorkloadScaleInput{Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid",
		Snapshot: site.snapshot, WorkloadScaleTarget: siteWorkloadTarget(), Replicas: new(4)}
	submit := func(key string, status int) operations.Operation {
		t.Helper()
		return submitSiteWorkloadOperation(t, site.api, path, key, site.version, input, status)
	}
	submit("site-no-allowlist", http.StatusForbidden)
	for _, invalid := range []string{
		`{"rules":[{"region":"other-site","action":"scale-workload"}]}`,
		`{"rules":[{"region":"dev-local","action":"start"}]}`,
	} {
		scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`, invalid, http.StatusBadRequest)
	}
	const allow = `{"rules":[{"region":"dev-local","action":"scale-workload"}]}`
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`, allow, http.StatusOK)
	captured := submit("site-scale-frozen", http.StatusAccepted)
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"1"`, `{"rules":[]}`, http.StatusOK)
	approveSiteWorkload(t, site.api, captured.ID, siteReviewerToken, http.StatusForbidden)
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"2"`, allow, http.StatusOK)
	// Cancel the old reservation before capturing the new rollout revision.
	workloadScaleHTTP(t, site.api, http.MethodPost, projectBudgetRoot+"/operations/"+captured.ID+"/cancellation", summaryAdmin, "", "", struct{}{}, http.StatusOK)
	op := submit("site-scale-once", http.StatusAccepted)
	if retry := submit("site-scale-once", http.StatusAccepted); retry.ID != op.ID {
		t.Fatalf("wrong admission replay: %+v %+v", op, retry)
	}
	var details operations.Operation
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, site.api, http.MethodGet, projectBudgetRoot+"/operations/"+op.ID,
		summaryAdmin, "", "", nil, http.StatusOK), &details)
	if details.RolloutBinding == nil || details.RolloutBinding.Destination.PolicyRevision != 3 {
		t.Fatalf("wrong rollout captured at admission: %+v", details.RolloutBinding)
	}
	approveSiteWorkload(t, site.api, op.ID, summaryAdmin, http.StatusForbidden)
	if scaler.writes.Load() != 0 {
		t.Fatal("site wrote before independent approval")
	}
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	var observationDue time.Time
	err := site.db.QueryRowContext(t.Context(), `INSERT INTO cmp_operation_read_budgets
		(provider,tenant_id,account_id,region,api_class,action,min_interval_ms,next_at)
		VALUES ('kubernetes-site','tenant','dev-kube','dev-local','observation','scale-workload',1,clock_timestamp()+interval '5 minutes')
		RETURNING next_at`).Scan(&observationDue)
	if err != nil {
		t.Fatal(err)
	}
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	waitWorkloadScale(t, site.db, op.ID, "observing")
	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	expediteWorkloadScale(t, site.db, op.ID)
	waitKubernetesSiteReadDeferral(t, site.db, op.ID, "observing", 1, observationDue)
	execBillingSummary(t, site.db, `UPDATE cmp_operation_read_budgets SET next_at='-infinity' WHERE provider='kubernetes-site'`)
	expediteWorkloadScale(t, site.db, op.ID)
	if reason := waitWorkloadScale(t, site.db, op.ID, "succeeded"); reason != "workload_scale_observed" || scaler.replicas.Load() != 4 || scaler.writes.Load() != 1 {
		t.Fatalf("site scale did not reconcile one conditional write: %s, writes=%d", reason, scaler.writes.Load())
	}
	assertSiteWorkloadApprovalEvents(t, site, op.ID)
	assertSiteConvergence(t, site, op.ID, func(at int32) {
		versionReads.Store(0)
		upgradeAt.Store(at)
	})
}

func assertSiteWorkloadApprovalEvents(t *testing.T, site siteWriteFixture, operation string) {
	t.Helper()
	var page operations.EventPage
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, site.api, http.MethodGet,
		projectBudgetRoot+"/operations/"+operation+"/events", summaryAdmin, "", "", nil, http.StatusOK), &page)
	if page.HasMore || len(page.Events) < 4 {
		t.Fatalf("operation events do not cover the workload lifecycle: %+v", page)
	}
	pending, approval, dispatch := page.Events[0], page.Events[1], page.Events[2]
	lifecycle := operations.OperationEvidenceLifecycle{Approval: approval, Dispatch: dispatch, Complete: page.Events[len(page.Events)-1]}
	if pending.Status != "awaiting_approval" || pending.Sequence >= approval.Sequence || pending.RecordedAt.After(approval.RecordedAt) ||
		pending.CursorFingerprint != pending.CursorFingerprintFor(operation) || !lifecycle.Valid(operation) {
		t.Fatalf("site workload events could not establish independent approval before dispatch: %+v", page)
	}
}

func assertSiteConvergence(t *testing.T, site siteWriteFixture, operation string, upgradeAt func(int32)) {
	t.Helper()
	project := identity.Scope{Tenant: "tenant", Project: "finance"}
	collect := func() (operations.WorkloadConvergenceReport, error) {
		t.Helper()
		var output bytes.Buffer
		err := cloud.RunWorkloadConvergence(t.Context(), operations.NewStore(site.db), project, summaryAdmin, site.manifest, operation, &output)
		var report operations.WorkloadConvergenceReport
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
			t.Fatalf("decode site convergence: %v (%v)", decodeErr, err)
		}
		return report, err
	}
	if report, err := collect(); err != nil || !report.Passed || report.KubernetesGitVersion != siteWorkloadGitVersion ||
		report.Observation == nil || !report.Observation.Matches("Deployment", 4) {
		t.Fatalf("site convergence was not verified: %+v (%v)", report, err)
	}
	for _, at := range []int32{1, 2} {
		upgradeAt(at)
		if report, err := collect(); err == nil || report.Passed || report.Observation != nil ||
			report.Failure != provider.PreconditionFailed || report.KubernetesGitVersion != "" {
			t.Fatalf("site convergence accepted version drift at check %d: %+v (%v)", at, report, err)
		}
	}
	upgradeAt(0)
	execBillingSummary(t, site.db, `INSERT INTO cmp_cloud_read_budgets(provider,tenant_id,account_id,api_class,min_interval_ms,next_at)
		VALUES ('kubernetes-site','tenant','dev-kube','identity',1,clock_timestamp()+interval '1 hour')`)
	if report, err := collect(); err == nil || report.Passed || report.Observation != nil || report.Failure != provider.Throttled {
		t.Fatalf("site convergence bypassed the shared budget: %+v (%v)", report, err)
	}
}

func testSiteWorkloadRestart(t *testing.T) {
	const path = projectBudgetRoot + "/kubernetes-workloads/restart"
	restart := &restartFixture{kind: "Deployment", resource: "deployments", generation: 7, ready: true}
	var upgraded atomic.Bool
	collector := &workloadFixture{alternateBearer: restartWriterBearer, mutation: func(w http.ResponseWriter, r *http.Request) bool {
		return restart.serve(t, w, r)
	}, siteVersion: func(*http.Request) string {
		if upgraded.Load() {
			return "v1.31.4+k3s2"
		}
		return siteWorkloadGitVersion
	}}
	site := prepareSiteWorkloadWriter(t, collector, "restart")
	const allow = `{"rules":[{"region":"dev-local","action":"restart-workload"}]}`
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`, allow, http.StatusOK)
	input := operations.WorkloadRestartInput{Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid", Snapshot: site.snapshot, WorkloadScaleTarget: siteWorkloadTarget()}
	op := submitSiteWorkloadOperation(t, site.api, path, "site-restart-once", site.version, input, http.StatusAccepted)
	workloadScaleHTTP(t, site.api, http.MethodPost, strings.Replace(path, "/finance/", "/shared/", 1), summaryAdmin,
		"foreign-site-restart", site.version, input, http.StatusForbidden)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	waitWorkloadScale(t, site.db, op.ID, "observing")
	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	restart.mu.Lock()
	restart.ready = true
	restart.mu.Unlock()
	expediteWorkloadScale(t, site.db, op.ID)
	if reason := waitWorkloadScale(t, site.db, op.ID, "succeeded"); reason != operations.WorkloadRestartConverged {
		t.Fatalf("unexpected restart outcome: %s", reason)
	}
	if report, err := readKubernetesSiteRestartVersionEvidence(t, site, op.ID); err != nil || !report.Passed || report.KubernetesGitVersion != siteWorkloadGitVersion {
		t.Fatalf("restart at admitted version could not be verified: %+v (%v)", report, err)
	}
	upgraded.Store(true)
	if report, err := readKubernetesSiteRestartVersionEvidence(t, site, op.ID); err == nil || report.Passed || report.Failure != provider.PreconditionFailed {
		t.Fatalf("restart evidence was accepted after the site version changed: %+v (%v)", report, err)
	}
	input.Snapshot = readSiteWorkloads(t, site.api, localKubeWorkloads, http.StatusOK).Snapshot
	clearKubernetesSiteInventoryVersion(t, site)
	workloadScaleHTTP(t, site.api, http.MethodPost, path, summaryAdmin, "restart-unversioned-site", site.version, input, http.StatusPreconditionFailed)
	restart.mu.Lock()
	defer restart.mu.Unlock()
	if restart.patchCalls != 1 || restart.marker != op.ID || restart.generation != 8 {
		t.Fatalf("expected one verified restart: writes=%d, marker=%s, generation=%d", restart.patchCalls, restart.marker, restart.generation)
	}
}

func prepareSiteWorkloadWriter(t *testing.T, collector *workloadFixture, action string) siteWriteFixture {
	t.Helper()
	const ref = "site/fixture-writer"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/version" && r.Header.Get("Authorization") == "Bearer "+workloadBearer {
			w.Header().Set("Content-Type", "application/json")
			version := siteWorkloadGitVersion
			if collector.siteVersion != nil {
				version = collector.siteVersion(r)
			}
			writeWorkloadFixture(t, w, map[string]string{"gitVersion": version})
			return
		}
		collector.serve(t, w, r)
	}))
	profile, path := saveLocalKubernetesFixture(t, ref, server)
	token := scaleFixtureBearer
	switch action {
	case "restart":
		token = restartWriterBearer
	case "cronjob":
		token = cronJobWorkerToken
	}
	return prepareSiteWorkloadConnection(t, profile, path, action, token, nil)
}

func prepareSiteWorkloadConnection(t *testing.T, profile cloud.KubernetesSiteProfile, path, action, writerToken string,
	writerAccount *kubernetes.ServiceAccountBinding,
) siteWriteFixture {
	t.Helper()
	db, api := setupBillingSummary(t)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		fmt.Sprintf(`{"id":"dev-kube","provider":"kubernetes-site","credential_ref":%q}`, profile.Ref), http.StatusCreated)
	verify := []string{"verify-kubernetes-site", "tenant", localKubeAccount}
	if err := cloud.RunKubernetesSite(t.Context(), db, verify, path); err != nil {
		t.Fatal(err)
	}
	scheduleResponse(t, api, http.MethodPatch, siteWriteAccountPath, summaryAdmin, `"2"`, `{"action":"enable-write"}`, http.StatusOK)
	profile.CredentialRevision = 3
	writerPath := filepath.Join(filepath.Dir(path), "workload-writer.json")
	writerTokenPath := filepath.Join(filepath.Dir(path), "workload-writer-token")
	if err := os.WriteFile(writerTokenPath, []byte(writerToken), 0600); err != nil {
		t.Fatal(err)
	}
	remote, _ := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	writer := cloud.ClusterWorkloadProfile{CloudIdentity: remote, CredentialRevision: profile.CredentialRevision, Config: profile.Config}
	writer.Token, writer.TokenFile = "", writerTokenPath
	if writerAccount != nil {
		writer.ServiceAccount = writerAccount
	}
	switch action {
	case "scale":
		profile.ScaleWriter = writerPath
		saveWorkloadProfile(t, writerPath, cloud.WorkloadScaleProfile{ClusterWorkloadProfile: writer, MaxReplicas: 8})
	case "cronjob":
		profile.CronJobWriter = writerPath
		saveWorkloadProfile(t, writerPath, writer)
	default:
		profile.RestartWriter = writerPath
		saveWorkloadProfile(t, writerPath, writer)
	}
	saveWorkloadProfile(t, path, profile)
	scan := []string{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"}
	if err := cloud.RunKubernetesSite(t.Context(), db, scan, path); err != nil {
		t.Fatal(err)
	}
	registerSiteReviewer(t, db)
	scheduleBody := fmt.Sprintf(`{"kind":"kubernetes-workloads","region":%q,"target_id":%q,"interval_seconds":600,"enabled":true}`, profile.Site, profile.IdentityUID)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, siteWriteAccountPath+"/inventory-schedules", summaryAdmin, "", scheduleBody, http.StatusCreated))
	profiles := map[string]string{profile.Ref: path}
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, profiles, nil))
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	stop()
	wait()
	workloads := readSiteWorkloads(t, api, siteWorkloadURL(profile.IdentityUID), http.StatusOK)
	manifest := filepath.Join(filepath.Dir(path), "worker.json")
	saveWorkloadProfile(t, manifest, profiles)
	return siteWriteFixture{db: db, api: api, manifest: manifest, writerPath: writerPath, snapshot: workloads.Snapshot, version: `"3"`}
}

func siteWorkloadURL(cluster string) string {
	return projectBudgetRoot + "/assets/kubernetes-clusters/" + cluster + "/workloads?account=" + localKubeAccount + "&region=" + localKubeSite
}

func registerSiteReviewer(t *testing.T, db *sql.DB) {
	t.Helper()
	execBillingSummary(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
		('tenant','site-reviewer','service','test','site-reviewer');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','finance','site-reviewer','approver')`)
	digest := sha256.Sum256([]byte(siteReviewerToken))
	execBillingSummary(t, db, `INSERT INTO cmp_service_tokens (tenant_id,principal_id,token_hash,expires_at)
		VALUES ('tenant','site-reviewer',$1,now()+interval '1 hour')`, digest[:])
}

func siteWorkloadTarget() provider.WorkloadScaleTarget {
	return provider.WorkloadScaleTarget{UID: "uid-billing", Namespace: "allowed", Kind: "Deployment", Name: "billing"}
}

func submitSiteWorkloadOperation(t *testing.T, api http.Handler, path, key, revision string, body any, status int) operations.Operation {
	t.Helper()
	w := workloadScaleHTTP(t, api, http.MethodPost, path, summaryAdmin, key, revision, body, status)
	var result operations.Operation
	if status == http.StatusAccepted {
		testsupport.DecodeProjectData(t, w, &result)
		if result.Status != "awaiting_approval" {
			t.Fatalf("Kubernetes site operation bypassed approval: %+v", result)
		}
	}
	return result
}

func approveSiteWorkload(t *testing.T, api http.Handler, id, token string, status int) {
	t.Helper()
	workloadScaleHTTP(t, api, http.MethodPost, projectBudgetRoot+"/operations/"+id+"/approval", token, "", "", operations.Approval{Decision: "approve"}, status)
}
