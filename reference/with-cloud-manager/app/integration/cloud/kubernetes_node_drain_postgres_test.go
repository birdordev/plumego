package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const drainReaderToken = "fixture-site-drain-preview-reader"

func TestAcceptanceKubernetesNodeDrainPreflight(t *testing.T) {
	db, api := setupBillingSummary(t)
	fixture := &nodeDrainFixture{db: db}
	manifest, snapshot := prepareNodeDrainSite(t, db, api, fixture)
	if !cloudmanager.ValidCommand([]string{"preflight-node-drain", "tenant", "finance"}) {
		t.Fatal("missing node drain CLI command")
	}
	input, err := json.Marshal(operations.NodeDrainPreviewInput{
		Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid", Snapshot: snapshot, OwnershipRevision: 2,
		NodeDrainTarget: provider.NodeDrainTarget{UID: "server-uid", Name: "server-z"},
	})
	if err != nil {
		t.Fatal(err)
	}
	store := operations.NewStore(db)
	run := func(project string) (string, error) {
		var out bytes.Buffer
		err := cloud.RunNodeDrainPreflight(t.Context(), store, identity.Scope{Tenant: "tenant", Project: project},
			summaryAdmin, manifest, bytes.NewReader(input), &out)
		return out.String(), err
	}
	out, err := run("finance")
	if err != nil {
		t.Fatal(err)
	}
	preview := checkDrainReport(t, out)
	repeated, err := run("finance")
	if err != nil || checkDrainReport(t, repeated).Fingerprint != preview.Fingerprint {
		t.Fatalf("same plan did not reproduce its fingerprint: %v", err)
	}
	checkDrainPodBudgetPolicy(t, fixture, preview, func() (string, error) { return run("finance") })
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	before := fixture.calls.Load()
	if output, err := run("shared"); err == nil || output != "" || fixture.calls.Load() != before {
		t.Fatalf("shared project read the maintenance plan: %v", err)
	}
	fixture.inconsistent.Store(true)
	if output, err := run("finance"); !provider.IsFailure(err, provider.InvalidResponse) || output != "" {
		t.Fatalf("mixed pod collection versions returned a plan: %v", err)
	}
	fixture.inconsistent.Store(false)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_read_budgets(provider,remote_identity,region,api_class,min_interval_ms,next_at)
		VALUES ('kubernetes-site','kubernetes-site:anchor-uid:dev-local','dev-local','identity',25,clock_timestamp()+interval '1 hour')`)
	before = fixture.calls.Load()
	if output, err := run("finance"); !provider.IsFailure(err, provider.Throttled) || output != "" || fixture.calls.Load() != before {
		t.Errorf("node drain preview bypassed identity capacity: calls=%d error=%v", fixture.calls.Load()-before, err)
	}
	execBillingSummary(t, db, `DELETE FROM cmp_cloud_read_budgets WHERE provider='kubernetes-site' AND api_class='identity'`)
	fixture.rotate.Store(true)
	if output, err := run("finance"); err == nil || output != "" || fixture.rotatedAt.Load() == 0 || fixture.calls.Load() != fixture.rotatedAt.Load() {
		t.Fatalf("credential rotation allowed more preview requests: first=%d final=%d error=%v", fixture.rotatedAt.Load(), fixture.calls.Load(), err)
	}
}

func prepareNodeDrainSite(t *testing.T, db *sql.DB, api http.Handler, fixture *nodeDrainFixture) (string, string) {
	t.Helper()
	const ref = "site/node-drain"
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"dev-kube","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	profile, path := saveLocalKubernetesFixture(t, ref, server)
	profile.NodeReader = filepath.Join(filepath.Dir(path), "nodes-reader.json")
	profile.NodeDrainReader = filepath.Join(filepath.Dir(path), "drain-reader.json")
	reader := cloud.SiteNodeProfile{CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 2, Token: nodeBearer}
	saveWorkloadProfile(t, profile.NodeReader, reader)
	reader.Token = drainReaderToken
	saveWorkloadProfile(t, profile.NodeDrainReader, reader)
	saveWorkloadProfile(t, path, profile)
	for _, args := range [][]string{
		{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"},
	} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	const body = `{"kind":"kubernetes-nodes","region":"dev-local","target_id":"anchor-uid","interval_seconds":600,"enabled":true}`
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, siteWriteAccountPath+"/inventory-schedules", summaryAdmin, "", body, http.StatusCreated))
	profiles := map[string]string{ref: path}
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, profiles, nil))
	defer func() { stop(); wait() }()
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	nodes := readSiteNodes(t, api, localKubeNodes, http.StatusOK)
	manifest := filepath.Join(filepath.Dir(path), "controller.json")
	saveWorkloadProfile(t, manifest, profiles)
	return manifest, nodes.Snapshot
}

func checkDrainReport(t *testing.T, output string) provider.NodeDrainPreview {
	t.Helper()
	preview := decodeDrainReport(t, output)
	want := map[string]string{"app-a": "", "app-b": "disruption_budget_exhausted", "daemon": "daemon_set", "stateful-local": "local_pod_data"}
	for _, pod := range preview.Pods {
		if reason, found := want[pod.Name]; !found || reason != pod.Reason || pod.Namespace != "allowed" {
			t.Fatalf("unexpected pod disposition: %+v", pod)
		}
	}
	return preview
}

func decodeDrainReport(t *testing.T, output string) provider.NodeDrainPreview {
	t.Helper()
	for _, private := range []string{drainReaderToken, "private-sibling", "hidden-pod", "private-label"} {
		if strings.Contains(output, private) {
			t.Fatal("preflight exposed private cluster metadata")
		}
	}
	var report struct {
		Preview provider.NodeDrainPreview `json:"preview"`
	}
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	preview := report.Preview
	if preview.Cordoned || len(preview.Pods) != 4 || len(preview.Fingerprint) != 64 || preview.OutsideScope != 1 || preview.OutsideScopeSkipped != 1 {
		t.Fatalf("unexpected impact preview: %+v", preview)
	}
	return preview
}

type nodeDrainFixture struct {
	db           *sql.DB
	inventory    siteNodeSchedulingFixture
	calls        atomic.Int32
	inconsistent atomic.Bool
	rotate       atomic.Bool
	rotatedAt    atomic.Int32
	budgetReads  atomic.Int32
	budget       atomic.Pointer[drainBudgetScenario]
}

func (f *nodeDrainFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer "+drainReaderToken {
		f.inventory.serve(t, w, r)
		return
	}
	f.calls.Add(1)
	if r.Method != http.MethodGet {
		t.Error("preflight attempted to mutate the cluster")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/api/v1/namespaces/anchor":
		writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "Namespace",
			"metadata": map[string]string{"name": "anchor", "uid": "anchor-uid"}})
	case "/api/v1/nodes/server-z":
		writeWorkloadFixture(t, w, f.inventory.node())
	case "/api/v1/pods":
		f.pods(t, w, r)
	case "/apis/policy/v1/namespaces/allowed/poddisruptionbudgets":
		f.budgetReads.Add(1)
		spec := map[string]any{"selector": map[string]any{"matchLabels": map[string]string{"service": "private-label"}}}
		status := map[string]int{"observedGeneration": 2, "disruptionsAllowed": 1}
		if scenario := f.budget.Load(); scenario != nil {
			spec["unhealthyPodEvictionPolicy"] = scenario.policy
			status["disruptionsAllowed"], status["currentHealthy"], status["desiredHealthy"] = scenario.allowed, scenario.current, scenario.desired
		}
		writeWorkloadFixture(t, w, map[string]any{"apiVersion": "policy/v1", "kind": "PodDisruptionBudgetList",
			"metadata": map[string]string{"resourceVersion": "42"}, "items": []any{map[string]any{
				"metadata": map[string]any{"namespace": "allowed", "name": "app-budget", "uid": "pdb-uid", "generation": 2},
				"spec":     spec,
				"status":   status,
			}}})
	default:
		t.Error("preflight escaped the approved scopes")
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *nodeDrainFixture) pods(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	query := r.URL.Query()
	if query.Get("fieldSelector") != "spec.nodeName=server-z" || query.Get("limit") != "100" {
		t.Error("missing bounded node selector")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.rotate.CompareAndSwap(true, false) {
		if _, err := f.db.ExecContext(r.Context(), `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE account_id='dev-kube'`); err != nil {
			t.Error(err)
		}
		f.rotatedAt.Store(f.calls.Load())
	}
	meta := map[string]string{"resourceVersion": "31"}
	var items []map[string]any
	switch query.Get("continue") {
	case "":
		meta["continue"] = "page-two"
		items = []map[string]any{makeDrainPod("allowed", "app-b", "ReplicaSet", false), makeDrainPod("allowed", "daemon", "DaemonSet", false)}
	case "page-two":
		if f.inconsistent.Load() {
			meta["resourceVersion"] = "32"
		}
		items = []map[string]any{
			makeDrainPod("allowed", "app-a", "ReplicaSet", false), makeDrainPod("allowed", "stateful-local", "StatefulSet", true),
			makeDrainPod("private-sibling", "hidden-pod", "ReplicaSet", false), makeDrainPod("private-sibling", "hidden-daemon", "DaemonSet", false),
		}
	default:
		t.Error("unexpected pod cursor")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if scenario := f.budget.Load(); scenario != nil {
		for _, item := range items {
			name := item["metadata"].(map[string]any)["name"].(string)
			if status, found := scenario.pods[name]; found {
				item["status"] = status
			}
		}
	}
	writeWorkloadFixture(t, w, map[string]any{"kind": "PodList", "apiVersion": "v1", "metadata": meta, "items": items})
}

func makeDrainPod(namespace, name, controller string, local bool) map[string]any {
	spec := map[string]any{"nodeName": "server-z"}
	if local {
		spec["volumes"] = []map[string]any{{"name": "scratch", "emptyDir": map[string]string{}}}
	}
	return map[string]any{"metadata": map[string]any{"namespace": namespace, "name": name, "uid": name + "-uid",
		"labels": map[string]string{"service": "private-label"}, "ownerReferences": []map[string]any{{
			"controller": true, "apiVersion": "apps/v1", "kind": controller, "name": "owner", "uid": "owner-uid",
		}}}, "spec": spec}
}
