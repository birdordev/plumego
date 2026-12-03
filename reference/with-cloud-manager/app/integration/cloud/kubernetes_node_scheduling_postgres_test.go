package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const siteNodeWriteToken = "fixture-node-maintenance-writer"
const siteNodeSchedulingPath = projectBudgetRoot + "/kubernetes-nodes/scheduling"
const nodeChangeAnnotation = "cloud-manager.plumego.io/node-scheduling-operation"
const allowSiteNodeScheduling = `{"rules":[{"region":"dev-local","action":"set-node-scheduling"}]}`

func TestAcceptanceKubernetesNodeScheduling(t *testing.T) {
	t.Run("cordon", func(t *testing.T) { testSiteNodeScheduling(t, true) })
	t.Run("uncordon", func(t *testing.T) { testSiteNodeScheduling(t, false) })
}

func testSiteNodeScheduling(t *testing.T, desired bool) {
	t.Helper()
	fixture := siteNodeSchedulingFixture{unschedulable: !desired}
	if !desired {
		scale := &scaleFixture{}
		scale.replicas.Store(2)
		fixture.recovery = &convergenceFixture{scale: scale}
	}
	site := prepareSiteNodeScheduler(t, &fixture)
	input := operations.NodeSchedulingInput{
		Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid", Snapshot: site.snapshot,
		UID: "server-uid", Name: "server-z", Unschedulable: &desired,
	}
	submitSiteWorkloadOperation(t, site.api, siteNodeSchedulingPath, "node-denied", site.version, input, http.StatusForbidden)
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`, allowSiteNodeScheduling, http.StatusOK)
	submitSiteWorkloadOperation(t, site.api, siteNodeSchedulingPath, "node-wrong-revision", `"2"`, input, http.StatusPreconditionFailed)
	stale := input
	stale.Snapshot = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	submitSiteWorkloadOperation(t, site.api, siteNodeSchedulingPath, "node-stale-snapshot", site.version, stale, http.StatusPreconditionFailed)
	execBillingSummary(t, site.db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	submitSiteWorkloadOperation(t, site.api, strings.Replace(siteNodeSchedulingPath, "/finance/", "/shared/", 1),
		"node-shared", site.version, input, http.StatusForbidden)

	frozen := submitSiteWorkloadOperation(t, site.api, siteNodeSchedulingPath, "node-freeze", site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, frozen.ID, siteReviewerToken, http.StatusOK)
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"1"`, `{"rules":[]}`, http.StatusOK)
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	if reason := waitWorkloadScale(t, site.db, frozen.ID, "failed"); reason != "dispatch_unavailable" {
		t.Fatalf("revoked policy did not fence the approved task: %s", reason)
	}
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"2"`, allowSiteNodeScheduling, http.StatusOK)
	assertStaleSiteNodeSchedulingVersion(t, site, &fixture, input)
	op := submitSiteNodeCLIOperation(t, site.api, input)
	replay := submitSiteWorkloadOperation(t, site.api, siteNodeSchedulingPath, "node-cli", site.version, input, http.StatusAccepted)
	if replay.ID != op.ID {
		t.Fatal("replay produced another node scheduling task")
	}
	approveSiteWorkload(t, site.api, op.ID, summaryAdmin, http.StatusForbidden)
	var details operations.Operation
	testsupport.DecodeProjectData(t, scheduleResponse(t, site.api, http.MethodGet, projectBudgetRoot+"/operations/"+op.ID,
		summaryAdmin, "", "", http.StatusOK), &details)
	if details.NodeSchedulingIntent == nil || details.NodeSchedulingIntent.UID != input.UID ||
		details.NodeSchedulingIntent.Unschedulable != desired || details.NodeSchedulingIntent.Snapshot != site.snapshot ||
		details.NodeSchedulingIntent.KubernetesVersion != testNodeSchedulingVersion || details.NodeSchedulingIntent.VersionObservedAt.IsZero() {
		t.Fatalf("approval is missing the exact node intent: %+v", details.NodeSchedulingIntent)
	}
	wantBinding := operations.RolloutVersion{PolicyRevision: 3, CredentialRevision: 3}
	if details.RolloutBinding == nil || details.RolloutBinding.Destination != wantBinding {
		t.Fatalf("node operation is missing its captured rollout and credential versions: %+v", details.RolloutBinding)
	}
	fixture.mu.Lock()
	writes := fixture.writes
	fixture.mu.Unlock()
	if writes != 0 {
		t.Fatal("node was written before independent approval")
	}
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	waitWorkloadScale(t, site.db, op.ID, "observing")
	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	expediteWorkloadScale(t, site.db, op.ID)
	waitWorkloadScale(t, site.db, op.ID, "needs_review")
	fixture.mu.Lock()
	fixture.blockReader = false
	fixture.mu.Unlock()
	workloadScaleHTTP(t, site.api, http.MethodPost, projectBudgetRoot+"/operations/"+op.ID+"/retry-observation",
		siteReviewerToken, "", "", operations.ObservationRetry{EvidenceRef: "node-read-restored"}, http.StatusOK)
	if reason := waitWorkloadScale(t, site.db, op.ID, "succeeded"); reason != operations.NodeSchedulingObserved {
		t.Fatalf("wrong terminal proof: %s", reason)
	}
	checkSiteNodeSchedulingEvidence(t, site, &fixture, op.ID, desired)
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.writes != 1 || fixture.operation != op.ID || fixture.unschedulable != desired {
		t.Fatalf("write was not reconciled exactly once: writes=%d, marker=%s", fixture.writes, fixture.operation)
	}
}

func assertStaleSiteNodeSchedulingVersion(t *testing.T, site siteWriteFixture, fixture *siteNodeSchedulingFixture,
	input operations.NodeSchedulingInput,
) {
	t.Helper()
	op := submitSiteWorkloadOperation(t, site.api, siteNodeSchedulingPath, "node-admission-version", site.version, input, http.StatusAccepted)
	fixture.mu.Lock()
	fixture.readVersion = "v1.31.4+k3s2"
	fixture.mu.Unlock()
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	if reason := waitWorkloadScale(t, site.db, op.ID, "failed"); reason != "node_scheduling_preconditions_unconfirmed" {
		t.Fatalf("cluster upgrade did not fence the approved task: %s", reason)
	}
	var dispatches int
	if err := site.db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_instance_operation_events
		WHERE operation_id=$1 AND status='applying'`, op.ID).Scan(&dispatches); err != nil || dispatches != 0 {
		t.Fatalf("version mismatch was recorded as a dispatch: %d %v", dispatches, err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.readVersion = ""
	if fixture.writes != 0 {
		t.Fatalf("version mismatch reached Kubernetes: %d writes", fixture.writes)
	}
}

func TestAcceptanceKubernetesNodeSchedulingRechecksAuthorizationBeforeWrite(t *testing.T) {
	reached := make(chan struct{})
	proceed := make(chan struct{})
	fixture := siteNodeSchedulingFixture{}
	site := prepareSiteNodeScheduler(t, &fixture)
	fixture.mu.Lock()
	fixture.onVersion = func(ctx context.Context, read int) {
		if read == 2 {
			close(reached)
			select {
			case <-proceed:
			case <-ctx.Done():
			}
		}
	}
	fixture.mu.Unlock()
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`, allowSiteNodeScheduling, http.StatusOK)
	input := operations.NodeSchedulingInput{
		Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid", Snapshot: site.snapshot,
		UID: "server-uid", Name: "server-z", Unschedulable: new(true),
	}
	op := submitSiteWorkloadOperation(t, site.api, siteNodeSchedulingPath, "node-final-write-guard", site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	func() {
		defer close(proceed)
		select {
		case <-reached:
		case <-time.After(10 * time.Second):
			t.Fatal("worker did not reach the final remote version check")
		}
		scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"1"`, `{"rules":[]}`, http.StatusOK)
	}()
	if reason := waitWorkloadScale(t, site.db, op.ID, "failed"); reason != "dispatch_unavailable" {
		t.Fatalf("revocation after remote preflight did not fence the write: %s", reason)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.writes != 0 {
		t.Fatalf("revoked operation reached Kubernetes: %d writes", fixture.writes)
	}
}

func checkSiteNodeSchedulingEvidence(t *testing.T, site siteWriteFixture, fixture *siteNodeSchedulingFixture, operation string, desired bool) {
	t.Helper()
	project := identity.Scope{Tenant: "tenant", Project: "finance"}
	var output bytes.Buffer
	run := func(scope identity.Scope) error {
		output.Reset()
		return cloud.RunNodeSchedulingEvidence(t.Context(), operations.NewStore(site.db), scope, summaryAdmin, site.manifest, operation, nil, &output)
	}
	if err := run(identity.Scope{Tenant: "tenant", Project: "shared"}); err == nil || output.Len() != 0 {
		t.Fatal("another project obtained scheduling evidence")
	}
	if err := run(project); err != nil {
		t.Fatalf("scheduling evidence failed: %v %s", err, output.String())
	}
	var proof operations.NodeSchedulingEvidenceReport
	if err := json.Unmarshal(output.Bytes(), &proof); err != nil || !proof.Passed || proof.Observation == nil ||
		proof.Observation.Unschedulable == nil || *proof.Observation.Unschedulable != desired ||
		proof.InventoryVersion.Version != testNodeSchedulingVersion || proof.KubernetesGitVersion != testNodeSchedulingVersion ||
		!proof.Lifecycle.Valid(operation) {
		t.Fatalf("invalid scheduling evidence: %v %s", err, output.String())
	}
	fixture.mu.Lock()
	fixture.readVersion = "v1.32.1+k3s1"
	fixture.mu.Unlock()
	if err := run(project); err == nil || !strings.Contains(output.String(), `"passed":false`) {
		t.Fatal("evidence accepted a different live Kubernetes version")
	}
	fixture.mu.Lock()
	fixture.readVersion, fixture.operation = "", "out-of-band-marker"
	fixture.mu.Unlock()
	if err := run(project); err == nil || !strings.Contains(output.String(), `"passed":false`) ||
		strings.Contains(output.String(), "out-of-band-marker") {
		t.Fatal("evidence accepted or disclosed a foreign annotation")
	}
	fixture.mu.Lock()
	fixture.operation = operation
	fixture.mu.Unlock()
	if !desired {
		checkSiteNodeWorkloadRecovery(t, site, fixture.recovery, project, operation)
	}
}

func checkSiteNodeWorkloadRecovery(t *testing.T, site siteWriteFixture, fixture *convergenceFixture, project identity.Scope, operation string) {
	t.Helper()
	workloads := operations.NodeRecoveryWorkloads{{WorkloadScaleTarget: provider.WorkloadScaleTarget{
		Namespace: "allowed", Kind: "Deployment", Name: "billing", UID: "uid-billing",
	}, Replicas: 2}}
	for _, mode := range []int32{convergenceUnready, convergenceStaleGeneration, convergenceStable} {
		fixture.mode.Store(mode)
		var output bytes.Buffer
		err := cloud.RunNodeSchedulingEvidence(t.Context(), operations.NewStore(site.db), project, summaryAdmin, site.manifest, operation, workloads, &output)
		var report operations.NodeSchedulingEvidenceReport
		wantPass := mode == convergenceStable
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil ||
			report.Passed != wantPass || workloads.Match(report.WorkloadRecovery) != wantPass || (err == nil) != wantPass ||
			strings.Contains(output.String(), workloadValue) || strings.Contains(output.String(), workloadBearer) {
			t.Fatalf("unexpected workload recovery evidence for mode %d: %v %v", mode, err, decodeErr)
		}
	}
}

func prepareSiteNodeScheduler(t *testing.T, fixture *siteNodeSchedulingFixture) siteWriteFixture {
	t.Helper()
	db, api := setupBillingSummary(t)
	const ref = "site/node-maintenance"
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"dev-kube","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	profile, path := saveLocalKubernetesFixture(t, ref, server)
	if err := cloud.RunKubernetesSite(t.Context(), db, []string{"verify-kubernetes-site", "tenant", localKubeAccount}, path); err != nil {
		t.Fatal(err)
	}
	scheduleResponse(t, api, http.MethodPatch, siteWriteAccountPath, summaryAdmin, `"2"`, `{"action":"enable-write"}`, http.StatusOK)
	profile.CredentialRevision = 3
	profile.NodeReader = filepath.Join(filepath.Dir(path), "nodes-reader.json")
	profile.NodeWriter = filepath.Join(filepath.Dir(path), "nodes-writer.json")
	reader := cloud.SiteNodeProfile{CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 3, Token: nodeBearer}
	saveWorkloadProfile(t, profile.NodeReader, reader)
	writer := cloud.SiteNodeWriterProfile{SiteNodeProfile: reader, Nodes: []string{"server-z"}}
	writer.Token = siteNodeWriteToken
	saveWorkloadProfile(t, profile.NodeWriter, writer)
	saveWorkloadProfile(t, path, profile)
	if err := cloud.RunKubernetesSite(t.Context(), db, []string{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"}, path); err != nil {
		t.Fatal(err)
	}
	registerSiteReviewer(t, db)
	const body = `{"kind":"kubernetes-nodes","region":"dev-local","target_id":"anchor-uid","interval_seconds":600,"enabled":true}`
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, siteWriteAccountPath+"/inventory-schedules", summaryAdmin, "", body, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	defer func() { stop(); wait() }()
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	var nodes inventory.ClusterNodesPage
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, localKubeNodes, summaryAdmin, "", "", http.StatusOK), &nodes)
	manifest := filepath.Join(filepath.Dir(path), "worker.json")
	saveWorkloadProfile(t, manifest, map[string]string{ref: path})
	return siteWriteFixture{db: db, api: api, manifest: manifest, writerPath: profile.NodeWriter, snapshot: nodes.Snapshot, version: `"3"`}
}

func submitSiteNodeCLIOperation(t *testing.T, api http.Handler, input operations.NodeSchedulingInput) operations.Operation {
	t.Helper()
	server := httptest.NewTLSServer(api)
	defer server.Close()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	err = commands.RunOperationsClient(t.Context(),
		[]string{"set-node-scheduling", "tenant", "finance", "--idempotency-key", "node-cli", "--if-match", "3"},
		server.URL, summaryAdmin, bytes.NewReader(raw), &stdout, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	var operation operations.Operation
	if err := json.Unmarshal(stdout.Bytes(), &operation); err != nil || operation.Status != "awaiting_approval" || operation.ID == "" {
		t.Fatalf("CLI did not return an approval receipt: %s (%v)", stdout.String(), err)
	}
	return operation
}

type siteNodeSchedulingFixture struct {
	requests      atomic.Int32
	mu            sync.Mutex
	writes        int
	operation     string
	unschedulable bool
	blockReader   bool
	readVersion   string
	versionReads  int
	onVersion     func(context.Context, int)
	recovery      *convergenceFixture
}

const testNodeSchedulingVersion = "v1.31.4+k3s1"

func (f *siteNodeSchedulingFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.requests.Add(1)
	if f.recovery != nil && f.recovery.serve(t, w, r) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	reader := r.Header.Get("Authorization") == "Bearer "+nodeBearer
	writer := r.Header.Get("Authorization") == "Bearer "+siteNodeWriteToken
	normal := r.Header.Get("Authorization") == "Bearer "+workloadBearer
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/version" && (normal || reader):
		version := testNodeSchedulingVersion
		if reader {
			f.versionReads++
			if f.onVersion != nil {
				f.onVersion(r.Context(), f.versionReads)
			}
			if f.readVersion != "" {
				version = f.readVersion
			}
		}
		writeWorkloadFixture(t, w, map[string]string{"gitVersion": version})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/anchor" && (normal || reader || writer):
		writeWorkloadFixture(t, w, map[string]any{"kind": "Namespace", "apiVersion": "v1", "metadata": map[string]string{"name": "anchor", "uid": "anchor-uid"}})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes" && reader:
		writeWorkloadFixture(t, w, map[string]any{"kind": "NodeList", "apiVersion": "v1", "metadata": map[string]string{"resourceVersion": "22"},
			"items": []any{f.node()}})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes/server-z" && reader:
		if f.blockReader {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		writeWorkloadFixture(t, w, f.node())
	case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/nodes/server-z" && writer:
		f.apply(t, w, r)
	default:
		t.Error("unexpected node request, path or credential")
		w.WriteHeader(http.StatusForbidden)
	}
}

func (f *siteNodeSchedulingFixture) node() map[string]any {
	version := "21"
	if f.operation != "" {
		version = "22"
	}
	return map[string]any{"kind": "Node", "apiVersion": "v1",
		"metadata": map[string]any{"name": "server-z", "uid": "server-uid", "resourceVersion": version,
			"annotations": map[string]string{nodeChangeAnnotation: f.operation}},
		"spec":   map[string]bool{"unschedulable": f.unschedulable},
		"status": map[string]any{"conditions": []map[string]string{{"type": "Ready", "status": "True"}}},
	}
}

func (f *siteNodeSchedulingFixture) apply(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.writes++
	var patch struct {
		Metadata struct {
			UID             string            `json:"uid"`
			ResourceVersion string            `json:"resourceVersion"`
			Annotations     map[string]string `json:"annotations"`
		} `json:"metadata"`
		Spec struct {
			Unschedulable bool `json:"unschedulable"`
		} `json:"spec"`
	}
	if json.NewDecoder(r.Body).Decode(&patch) != nil || patch.Metadata.UID != "server-uid" || patch.Metadata.ResourceVersion != "21" ||
		patch.Metadata.Annotations[nodeChangeAnnotation] == "" || patch.Spec.Unschedulable == f.unschedulable {
		t.Error("unbound node scheduling patch")
		w.WriteHeader(http.StatusConflict)
		return
	}
	f.operation, f.unschedulable, f.blockReader = patch.Metadata.Annotations[nodeChangeAnnotation], patch.Spec.Unschedulable, true
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	if err := conn.Close(); err != nil {
		t.Error(err)
	}
}
