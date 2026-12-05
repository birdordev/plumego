package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const drainWriterToken = "fixture-site-pod-eviction-writer"
const siteDrainPath = projectBudgetRoot + "/kubernetes-nodes/drain"

func TestAcceptanceKubernetesNodeDrainOperation(t *testing.T) {
	fixture := &nodeDrainOperationFixture{inventory: siteNodeSchedulingFixture{unschedulable: true}, volumeMode: "nfs"}
	site, writer := prepareNodeDrainOperation(t, fixture)
	input := nodeDrainSubmitInput(t, site, fixture)
	submit := func(key string, status int) operations.Operation {
		t.Helper()
		return submitSiteWorkloadOperation(t, site.api, siteDrainPath, key, site.version, input, status)
	}
	submit("drain-forbidden", http.StatusForbidden)
	const allow = `{"rules":[{"region":"dev-local","action":"drain-node"}]}`
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`, allow, http.StatusOK)
	fixture.mu.Lock()
	fixture.extra = true
	fixture.mu.Unlock()
	drifted := submit("drain-forecast-drift", http.StatusAccepted)
	approveSiteWorkload(t, site.api, drifted.ID, siteReviewerToken, http.StatusOK)
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	if reason := waitWorkloadScale(t, site.db, drifted.ID, "failed"); reason != "node_drain_plan_changed" {
		stop()
		t.Fatalf("forecast bypassed a live Pod change: %s", reason)
	}
	stop()
	fixture.mu.Lock()
	fixture.extra = false
	fixture.mu.Unlock()
	tampered := input
	tampered.Pods = append([]operations.NodeDrainPodRef(nil), input.Pods...)
	tampered.Pods[0].UID = "replacement-pod-uid"
	rejected := submitSiteWorkloadOperation(t, site.api, siteDrainPath, "drain-tampered", site.version, tampered, http.StatusAccepted)
	approveSiteWorkload(t, site.api, rejected.ID, siteReviewerToken, http.StatusOK)
	stop = startWorkloadScaleWorker(t, site.db, site.manifest)
	if reason := waitWorkloadScale(t, site.db, rejected.ID, "failed"); reason != "node_drain_plan_changed" {
		stop()
		t.Fatalf("approval of a mismatched list reached dispatch: %s", reason)
	}
	stop()
	op := submit("cordoned-drain", http.StatusAccepted)
	if replay := submit("cordoned-drain", http.StatusAccepted); replay.ID != op.ID {
		t.Fatal("drain submission did not preserve its idempotency receipt")
	}
	approveSiteWorkload(t, site.api, op.ID, summaryAdmin, http.StatusForbidden)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	stop = startWorkloadScaleWorker(t, site.db, site.manifest)
	waitWorkloadScale(t, site.db, op.ID, "observing")
	stop()

	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.attemptA != 1 || fixture.attemptB != 0 {
		t.Errorf("first Pod was not the sole active eviction: %d/%d", fixture.attemptA, fixture.attemptB)
	}
	fixture.goneA = true
	fixture.mu.Unlock()
	expediteWorkloadScale(t, site.db, op.ID)
	stop = startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	waitNodeDrainStep(t, site.db, op.ID, 1, "absent", 1)

	saveWorkloadProfile(t, site.writerPath, writer)
	expediteWorkloadScale(t, site.db, op.ID)
	waitNodeDrainStep(t, site.db, op.ID, 2, "pending", 1)
	var delayed bool
	if err := site.db.QueryRowContext(t.Context(), `SELECT available_at>updated_at+interval '20 seconds'
		FROM cmp_operation_tasks WHERE id=$1`, op.ID).Scan(&delayed); err != nil || !delayed {
		t.Fatalf("lost the PDB delay: %v", err)
	}
	expediteWorkloadScale(t, site.db, op.ID)
	waitNodeDrainStep(t, site.db, op.ID, 2, "armed", 2)
	waitWorkloadScale(t, site.db, op.ID, "observing")
	expediteWorkloadScale(t, site.db, op.ID)
	if reason := waitWorkloadScale(t, site.db, op.ID, "needs_review"); reason != "node_drain_node_still_occupied" {
		t.Fatalf("new unsanctioned Pod did not stop final verification: %s", reason)
	}
	fixture.mu.Lock()
	fixture.extra = false
	fixture.mu.Unlock()
	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	workloadScaleHTTP(t, site.api, http.MethodPost, projectBudgetRoot+"/operations/"+op.ID+"/retry-observation",
		siteReviewerToken, "", "", operations.ObservationRetry{EvidenceRef: "new-pod-relocated-externally"}, http.StatusOK)
	expediteWorkloadScale(t, site.db, op.ID)
	if reason := waitWorkloadScale(t, site.db, op.ID, "succeeded"); reason != operations.NodeDrainObserved {
		t.Fatalf("drain did not converge from the saved steps: %s", reason)
	}
	assertDrainOperationReceipt(t, site, fixture, op.ID)
	assertNodeDrainLiveEvidence(t, site, fixture, op.ID)
}

func assertNodeDrainLiveEvidence(t *testing.T, site siteWriteFixture, fixture *nodeDrainOperationFixture, id string) {
	t.Helper()
	if !cloudmanager.ValidCommand([]string{"verify-node-drain", "tenant", "finance", id}) {
		t.Fatal("missing node drain evidence command")
	}
	read := func(project string) (operations.NodeDrainEvidenceReport, []byte, error) {
		t.Helper()
		var output bytes.Buffer
		scope := identity.Scope{Tenant: "tenant", Project: project}
		err := cloud.RunNodeDrainEvidence(t.Context(), operations.NewStore(site.db), scope, summaryAdmin, site.manifest, id, &output)
		var report operations.NodeDrainEvidenceReport
		if output.Len() != 0 {
			if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
				t.Fatal(decodeErr)
			}
		}
		return report, output.Bytes(), err
	}
	report, _, err := read("finance")
	if err != nil || !report.Passed || report.Operation != id || !report.Lifecycle.Valid(id) ||
		report.KubernetesGitVersion != "v1.31.4+k3s1" || len(report.Steps) != 2 ||
		report.Steps[0].Sends != 1 || report.Steps[1].Sends != 2 ||
		report.Observation == nil || !report.Observation.Matches(report.Plan.NodeDrainTarget) {
		t.Fatalf("read-only verification: %+v %v", report, err)
	}
	if _, output, err := read("shared"); err == nil || len(output) != 0 {
		t.Fatalf("another project obtained node evidence: %s (%v)", output, err)
	}

	fixture.mu.Lock()
	fixture.extra = true
	fixture.mu.Unlock()
	report, output, err := read("finance")
	if err == nil || report.Passed || report.Observation == nil || report.Observation.RemainingPods != 1 ||
		bytes.Contains(output, []byte("unapproved")) {
		t.Fatalf("unexpected drift evidence: %s (%v)", output, err)
	}
}

func assertDrainOperationReceipt(t *testing.T, site siteWriteFixture, fixture *nodeDrainOperationFixture, id string) {
	t.Helper()
	var details operations.Operation
	testsupport.DecodeProjectData(t, scheduleResponse(t, site.api, http.MethodGet, projectBudgetRoot+"/operations/"+id,
		summaryAdmin, "", "", http.StatusOK), &details)
	if details.NodeDrainIntent == nil || len(details.NodeDrainIntent.Steps) != 2 {
		t.Fatalf("operation detail is missing the durable plan: %+v", details.NodeDrainIntent)
	}
	for _, row := range details.NodeDrainIntent.Steps {
		if row.Phase != "absent" || row.Sends != row.Ordinal || (row.Name == "app-a" && len(row.StorageFingerprint) != 64) {
			t.Fatalf("wrong per-Pod ledger: %+v", row)
		}
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.attemptA != 1 || fixture.attemptB != 2 {
		t.Errorf("unexpected repeat dispatch: %d/%d", fixture.attemptA, fixture.attemptB)
	}
}

func waitNodeDrainStep(t *testing.T, db *sql.DB, id string, ordinal int, phase string, sends int) {
	t.Helper()
	pitrWait(t, "node drain step "+phase, func(ctx context.Context) (bool, error) {
		var observed bool
		err := db.QueryRowContext(ctx, `SELECT (phase,sends)=($3,$4) FROM cmp_node_drain_steps
			WHERE (operation_id,ordinal)=($1,$2)`, id, ordinal, phase, sends).Scan(&observed)
		return observed, err
	})
}

func prepareNodeDrainOperation(t *testing.T, fixture *nodeDrainOperationFixture) (siteWriteFixture, cloud.SiteNodeDrainWriterProfile) {
	t.Helper()
	db, api := setupBillingSummary(t)
	const ref = "site/drain-execution"
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"dev-kube","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	t.Cleanup(server.Close)
	profile, path := saveLocalKubernetesFixture(t, ref, server)
	if err := cloud.RunKubernetesSite(t.Context(), db, []string{"verify-kubernetes-site", "tenant", localKubeAccount}, path); err != nil {
		t.Fatal(err)
	}
	scheduleResponse(t, api, http.MethodPatch, siteWriteAccountPath, summaryAdmin, `"2"`, `{"action":"enable-write"}`, http.StatusOK)
	profile.CredentialRevision = 3
	profile.NodeReader = filepath.Join(filepath.Dir(path), "nodes-reader.json")
	profile.NodeDrainReader = filepath.Join(filepath.Dir(path), "drain-reader.json")
	profile.NodeDrainWriter = filepath.Join(filepath.Dir(path), "drain-writer.json")
	reader := cloud.SiteNodeProfile{CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 3, Token: nodeBearer}
	saveWorkloadProfile(t, profile.NodeReader, reader)
	reader.Token = drainReaderToken
	saveWorkloadProfile(t, profile.NodeDrainReader, reader)
	writer := cloud.SiteNodeDrainWriterProfile{SiteNodeProfile: reader, Nodes: []string{"server-z"}, Namespaces: []string{"allowed"}}
	writer.Token = drainWriterToken
	saveWorkloadProfile(t, profile.NodeDrainWriter, writer)
	saveWorkloadProfile(t, path, profile)
	if err := cloud.RunKubernetesSite(t.Context(), db, []string{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"}, path); err != nil {
		t.Fatal(err)
	}
	registerSiteReviewer(t, db)
	body := `{"kind":"kubernetes-nodes","region":"dev-local","target_id":"anchor-uid","interval_seconds":600,"enabled":true}`
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, siteWriteAccountPath+"/inventory-schedules", summaryAdmin, "", body, http.StatusCreated))
	profiles := map[string]string{ref: path}
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, profiles, nil))
	defer func() { stop(); wait() }()
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	snapshot := readSiteNodes(t, api, localKubeNodes, http.StatusOK)
	manifest := filepath.Join(filepath.Dir(path), "worker.json")
	saveWorkloadProfile(t, manifest, profiles)
	return siteWriteFixture{db: db, api: api, manifest: manifest, writerPath: profile.NodeDrainWriter, snapshot: snapshot.Snapshot, version: `"3"`}, writer
}

func nodeDrainSubmitInput(t *testing.T, site siteWriteFixture, fixture *nodeDrainOperationFixture) operations.NodeDrainInput {
	t.Helper()
	target := provider.NodeDrainTarget{UID: "server-uid", Name: "server-z"}
	fixture.inventory.mu.Lock()
	fixture.inventory.unschedulable = false
	fixture.inventory.mu.Unlock()
	before := readNodeDrainOperationPreview(t, site, target)
	fixture.inventory.mu.Lock()
	fixture.inventory.unschedulable = true
	fixture.inventory.mu.Unlock()
	after := readNodeDrainOperationPreview(t, site, target)
	if before.Cordoned || before.Fingerprint == before.AfterCordonFingerprint || !after.Cordoned ||
		after.AfterCordonFingerprint != "" || after.Fingerprint != before.AfterCordonFingerprint {
		t.Fatalf("preflight did not reproduce the forecast after cordon: before %+v, after %+v", before, after)
	}
	return makeNodeDrainStorageTestInput(site, after)

}

func readNodeDrainOperationPreview(t *testing.T, site siteWriteFixture, target provider.NodeDrainTarget) provider.NodeDrainPreview {
	t.Helper()
	input, err := json.Marshal(operations.NodeDrainPreviewInput{Account: localKubeAccount, Region: localKubeSite,
		AssetID: "anchor-uid", Snapshot: site.snapshot, OwnershipRevision: 3, NodeDrainTarget: target})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := cloud.RunNodeDrainPreflight(t.Context(), operations.NewStore(site.db), identity.Scope{Tenant: "tenant", Project: "finance"},
		summaryAdmin, site.manifest, bytes.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Preview provider.NodeDrainPreview `json:"preview"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || len(report.Preview.Fingerprint) != 64 || len(report.Preview.Pods) != 2 {
		t.Fatalf("invalid admission preflight: %v %s", err, output.String())
	}
	return report.Preview
}

type nodeDrainOperationFixture struct {
	inventory          siteNodeSchedulingFixture
	requests           atomic.Int32
	mu                 sync.Mutex
	attemptA, attemptB int
	goneA, goneB       bool
	extra              bool
	writerAnchors      int
	volumeMode         string
	onWriterAnchor     func(context.Context, int)
	interceptRead      func(http.ResponseWriter, *http.Request) bool
}

func (f *nodeDrainOperationFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.requests.Add(1)
	token := r.Header.Get("Authorization")
	reader, writer := token == "Bearer "+drainReaderToken, token == "Bearer "+drainWriterToken
	if !reader && !writer {
		f.inventory.serve(t, w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet && f.interceptRead != nil && f.interceptRead(w, r) {
		return
	}
	const podRoot = "/api/v1/namespaces/allowed/pods/"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/anchor":
		if writer && f.onWriterAnchor != nil {
			f.writerAnchors++
			f.onWriterAnchor(r.Context(), f.writerAnchors)
		}
		writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "Namespace",
			"metadata": map[string]string{"name": "anchor", "uid": "anchor-uid"}})
	case reader && r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes/server-z":
		f.inventory.mu.Lock()
		node := f.inventory.node()
		f.inventory.mu.Unlock()
		writeWorkloadFixture(t, w, node)
	case reader && r.Method == http.MethodGet && r.URL.Path == "/version":
		writeWorkloadFixture(t, w, map[string]string{"gitVersion": "v1.31.4+k3s1"})
	case reader && r.Method == http.MethodGet && r.URL.Path == "/api/v1/pods":
		if r.URL.Query().Get("fieldSelector") != "spec.nodeName=server-z" {
			t.Error("drain preview lost its node selector")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.listPods(t, w)
	case reader && r.Method == http.MethodGet && r.URL.Path == podRoot+"app-a":
		f.getPod(t, w, "app-a", f.goneA, f.attemptA > 0)
	case reader && r.Method == http.MethodGet && r.URL.Path == podRoot+"app-b":
		f.getPod(t, w, "app-b", f.goneB, false)
	case reader && r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/allowed/persistentvolumeclaims/app-data":
		f.writeDrainClaim(t, w)
	case reader && r.Method == http.MethodGet && r.URL.Path == "/api/v1/persistentvolumes/fixture-data":
		f.writeDrainVolume(t, w)
	case reader && r.Method == http.MethodGet && r.URL.Path == "/apis/apps/v1/namespaces/allowed/replicasets/owner":
		writeWorkloadFixture(t, w, map[string]any{"apiVersion": "apps/v1", "kind": "ReplicaSet", "metadata": map[string]string{
			"name": "owner", "uid": "owner-uid", "namespace": "allowed",
		}})
	case reader && r.Method == http.MethodGet && r.URL.Path == "/apis/policy/v1/namespaces/allowed/poddisruptionbudgets":
		writeWorkloadFixture(t, w, map[string]any{"apiVersion": "policy/v1", "kind": "PodDisruptionBudgetList",
			"metadata": map[string]string{"resourceVersion": "42"}, "items": []any{map[string]any{
				"metadata": map[string]any{"namespace": "allowed", "name": "app-budget", "uid": "pdb-uid", "generation": 2},
				"spec":     map[string]any{"selector": map[string]any{"matchLabels": map[string]string{"service": "private-label"}}},
				"status":   map[string]int{"observedGeneration": 2, "disruptionsAllowed": 1},
			}}})
	case writer && r.Method == http.MethodPost && r.URL.Path == podRoot+"app-a/eviction":
		f.evictPod(t, w, r, "app-a")
	case writer && r.Method == http.MethodPost && r.URL.Path == podRoot+"app-b/eviction":
		f.evictPod(t, w, r, "app-b")
	default:
		t.Errorf("unexpected node drain method or path: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusForbidden)
	}
}

func (f *nodeDrainOperationFixture) listPods(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	items := make([]any, 0, 2)
	if !f.goneA {
		items = append(items, f.drainOperationPod("app-a", f.attemptA > 0))
	}
	if !f.goneB {
		items = append(items, f.drainOperationPod("app-b", false))
	}
	if f.extra {
		items = append(items, f.drainOperationPod("unapproved", false))
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "PodList",
		"metadata": map[string]string{"resourceVersion": "40"}, "items": items})
}

func (f *nodeDrainOperationFixture) getPod(t *testing.T, w http.ResponseWriter, name string, absent, terminating bool) {
	t.Helper()
	if absent {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	writeWorkloadFixture(t, w, f.drainOperationPod(name, terminating))
}

func (f *nodeDrainOperationFixture) drainOperationPod(name string, terminating bool) map[string]any {
	pod := makeDrainPod("allowed", name, "ReplicaSet", false)
	meta, _ := pod["metadata"].(map[string]any)
	meta["resourceVersion"] = "41"
	if terminating {
		meta["deletionTimestamp"] = "2026-01-01T00:00:00Z"
	}
	pod["apiVersion"], pod["kind"] = "v1", "Pod"
	if name == "app-a" && f.volumeMode != "" {
		spec, _ := pod["spec"].(map[string]any)
		spec["volumes"] = []map[string]any{{"name": "app-data", "persistentVolumeClaim": map[string]string{"claimName": "app-data"}}}
	}
	return pod
}

func (f *nodeDrainOperationFixture) evictPod(t *testing.T, w http.ResponseWriter, r *http.Request, name string) {
	t.Helper()
	var request struct {
		DeleteOptions struct {
			Preconditions map[string]string `json:"preconditions"`
		} `json:"deleteOptions"`
	}
	if json.NewDecoder(r.Body).Decode(&request) != nil || request.DeleteOptions.Preconditions["uid"] != name+"-uid" ||
		request.DeleteOptions.Preconditions["resourceVersion"] != "41" {
		t.Error("eviction lost its Pod version or identity")
		w.WriteHeader(http.StatusConflict)
		return
	}
	if name == "app-a" {
		f.attemptA++
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
		return
	}
	f.attemptB++
	if !f.goneA {
		t.Error("second Pod was dispatched while the first remained")
		w.WriteHeader(http.StatusConflict)
		return
	}
	if f.attemptB == 1 {
		w.Header().Set("Retry-After", "25")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	f.goneB, f.extra = true, true
	writeWorkloadFixture(t, w, map[string]string{"apiVersion": "v1", "kind": "Status", "status": "Success"})
}
