package cloudtest

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const localKubeNodes = projectBudgetRoot + "/assets/kubernetes-clusters/anchor-uid/nodes?account=" + localKubeAccount + "&region=" + localKubeSite
const nodeBearer = "fixture-dedicated-node-reader"

func TestAcceptanceKubernetesSiteNodes(t *testing.T) {
	db, api := setupBillingSummary(t)
	const ref = "fixture/dev-kube-nodes"
	const endpoint = projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	var fixture siteNodeFixture
	profile, path := saveLocalKubernetesFixture(t, ref, httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	})))
	profile.NodeReader = filepath.Join(filepath.Dir(path), "nodes.json")
	profile.TokenFile = filepath.Join(filepath.Dir(path), "cluster-token")
	if err := os.WriteFile(profile.TokenFile, []byte(profile.Token), 0600); err != nil {
		t.Fatal(err)
	}
	profile.Token = ""
	saveWorkloadProfile(t, path, profile)
	nodes := cloud.SiteNodeProfile{CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 2,
		TokenFile: filepath.Join(filepath.Dir(path), "nodes-token")}
	if err := os.WriteFile(nodes.TokenFile, []byte(nodeBearer+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	saveWorkloadProfile(t, profile.NodeReader, nodes)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"dev-kube","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{
		{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"},
	} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	const plan = `{"kind":"kubernetes-nodes","region":"dev-local","target_id":"anchor-uid","enabled":true,"interval_seconds":60}`
	scheduleResponse(t, api, http.MethodPost, strings.Replace(endpoint, "/dev-kube/", "/tc/", 1), summaryAdmin, "", plan, http.StatusBadRequest)
	scheduleResponse(t, api, http.MethodPost, endpoint, summaryAdmin, "", strings.Replace(plan, "anchor-uid", "another-uid", 1), http.StatusBadRequest)
	readSiteNodes(t, api, localKubeNodes, http.StatusNotFound)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, endpoint, summaryAdmin, "", plan, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	defer func() { stop(); wait() }()
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	first := assertSiteNodePages(t, api)
	assertSiteNodesCLI(t, api, first.Snapshot)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	scheduleResponse(t, api, http.MethodGet, strings.Replace(localKubeInventory, "/finance/", "/shared/", 1), summaryAdmin, "", "", http.StatusOK)
	readSiteNodes(t, api, strings.Replace(localKubeNodes, "/finance/", "/shared/", 1), http.StatusNotFound)

	due := func() {
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
	}
	fixture.inconsistent.Store(true)
	due()
	waitSiteScheduleOutcome(t, db, schedule.ID, "failure")
	if got := readSiteNodes(t, api, localKubeNodes, http.StatusOK); got.Snapshot != first.Snapshot {
		t.Fatalf("inconsistent collection replaced complete snapshot: %s", got.Snapshot)
	}
	fixture.inconsistent.Store(false)
	fixture.duplicateCondition.Store(true)
	due()
	waitSiteScheduleOutcome(t, db, schedule.ID, "failure")
	if got := readSiteNodes(t, api, localKubeNodes, http.StatusOK); got.Snapshot != first.Snapshot {
		t.Fatal("a duplicate condition replaced the prior complete snapshot")
	}
	fixture.duplicateCondition.Store(false)
	due()
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	readSiteNodes(t, api, localKubeNodes+"&offset=1&snapshot="+first.Snapshot, http.StatusConflict)

	calls := fixture.nodeRequests.Load()
	nodes.CredentialRevision--
	saveWorkloadProfile(t, profile.NodeReader, nodes)
	due()
	waitSiteScheduleOutcome(t, db, schedule.ID, "failure")
	if fixture.nodeRequests.Load() != calls {
		t.Fatal("outdated node reader performed an API request")
	}
	execBillingSummary(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('tenant','dev-kube')`)
	readSiteNodes(t, api, localKubeNodes, http.StatusNotFound)
}

func assertSiteNodePages(t *testing.T, api http.Handler) inventory.ClusterNodesPage {
	t.Helper()
	first := readSiteNodes(t, api, localKubeNodes+"&limit=1", http.StatusOK)
	if len(first.Nodes) != 1 || first.Nodes[0].Name != "agent-a" || first.Nodes[0].Ready != "Unknown" ||
		first.Nodes[0].Conditions != (provider.NodeConditions{}) ||
		first.Total != 2 || first.Snapshot == "" || first.NextOffset != 1 {
		t.Fatalf("invalid first node page: %+v", first)
	}
	last := readSiteNodes(t, api, localKubeNodes+"&offset=1&snapshot="+first.Snapshot, http.StatusOK)
	if len(last.Nodes) != 1 || last.Nodes[0].Name != "server-z" || last.Nodes[0].Ready != "True" ||
		last.Nodes[0].Kubelet != "v1.31.4+k3s1" || !last.Nodes[0].Unschedulable ||
		last.Nodes[0].Capacity.CPU != "8" || last.Nodes[0].Allocatable.CPU != "7500m" ||
		last.Nodes[0].Allocatable.Storage != "48Gi" || last.NextOffset != 0 || last.Snapshot != first.Snapshot ||
		last.Nodes[0].Conditions != (provider.NodeConditions{MemoryPressure: "False", DiskPressure: "True", PIDPressure: "Unknown", NetworkUnavailable: "False"}) {
		t.Fatalf("invalid last node page: %+v", last)
	}
	readSiteNodes(t, api, localKubeNodes+"&offset=1", http.StatusBadRequest)
	return first
}

func assertSiteNodesCLI(t *testing.T, api http.Handler, snapshot string) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	defer server.Close()
	var output bytes.Buffer
	args := []string{"cluster-nodes", "tenant", "finance", "anchor-uid", "--account", localKubeAccount, "--region", localKubeSite,
		"--offset", "1", "--limit", "1", "--snapshot", snapshot}
	err := commands.RunAssetsClient(t.Context(), args, server.URL, summaryViewer, &output, server.Client().Transport)
	if err != nil || !strings.Contains(output.String(), `"name":"server-z"`) || strings.Contains(output.String(), "agent-a") {
		t.Fatalf("CLI did not read the requested node page: %v %s", err, &output)
	}
	for _, field := range []string{`"memory_pressure":"False"`, `"disk_pressure":"True"`, `"pid_pressure":"Unknown"`, `"network_unavailable":"False"`} {
		if !strings.Contains(output.String(), field) {
			t.Fatalf("CLI did not expose the standard condition %s", field)
		}
	}
}

func readSiteNodes(t *testing.T, api http.Handler, path string, status int) inventory.ClusterNodesPage {
	t.Helper()
	response := scheduleResponse(t, api, http.MethodGet, path, summaryAdmin, "", "", status)
	for _, private := range []string{nodeBearer, "fixture-private-node-address", "fixture-private-label", "fixture-condition-detail", "fixture-private-condition"} {
		if strings.Contains(response.Body.String(), private) {
			t.Fatal("node API exposed private upstream data")
		}
	}
	var result inventory.ClusterNodesPage
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, response, &result)
	}
	return result
}

type siteNodeFixture struct {
	inconsistent       atomic.Bool
	duplicateCondition atomic.Bool
	nodeRequests       atomic.Int32
	secondNode         atomic.Pointer[provider.ClusterNode]
}

func (f *siteNodeFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/api/v1/nodes" {
		f.nodeRequests.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+nodeBearer || r.Method != http.MethodGet || r.URL.Query().Get("limit") != "100" {
			t.Error("node request did not use the independent reader or expected collection parameters")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.list(t, w, r.URL.Query().Get("continue"))
		return
	}
	if r.URL.Path == "/version" && r.Method == http.MethodGet && r.Header.Get("Authorization") == "Bearer "+workloadBearer {
		writeWorkloadFixture(t, w, map[string]string{"gitVersion": "v1.31.4+k3s1"})
		return
	}
	fixture := workloadFixture{alternateBearer: nodeBearer}
	fixture.serve(t, w, r)
}

func (f *siteNodeFixture) list(t *testing.T, w http.ResponseWriter, cursor string) {
	t.Helper()
	conditions := []map[string]string{
		{"type": "Ready", "status": "True", "message": "fixture-condition-detail"},
		{"type": "MemoryPressure", "status": "False"},
		{"type": "DiskPressure", "status": "True", "reason": "fixture-condition-detail"},
		{"type": "PIDPressure", "status": "Unknown"},
		{"type": "NetworkUnavailable", "status": "False"},
		{"type": "fixture-private-condition", "status": "True"},
	}
	if f.duplicateCondition.Load() {
		conditions = append(conditions, map[string]string{"type": "DiskPressure", "status": "False"})
	}
	node := map[string]any{
		"metadata": map[string]any{"name": "server-z", "uid": "uid-server", "labels": map[string]string{"private": "fixture-private-label"}},
		"spec":     map[string]bool{"unschedulable": true},
		"status": map[string]any{
			"conditions": conditions,
			"addresses":  []map[string]string{{"type": "InternalIP", "address": "fixture-private-node-address"}},
			"nodeInfo":   map[string]string{"kubeletVersion": "v1.31.4+k3s1"},
			"capacity":   map[string]string{"cpu": "8", "memory": "16Gi"},
			"allocatable": map[string]string{
				"cpu": "7500m", "memory": "15Gi", "pods": "110", "ephemeral-storage": "48Gi",
			},
		},
	}
	meta := map[string]string{"resourceVersion": "4", "continue": "node-page-2"}
	switch cursor {
	case "":
	case "node-page-2":
		node = map[string]any{"metadata": map[string]string{"name": "agent-a", "uid": "uid-agent"}}
		if replacement := f.secondNode.Load(); replacement != nil {
			node = map[string]any{
				"metadata": map[string]string{"name": replacement.Name, "uid": replacement.UID},
				"status":   map[string]any{"conditions": siteNodeFixtureConditions(*replacement)},
			}
		}
		delete(meta, "continue")
		if f.inconsistent.Load() {
			meta["resourceVersion"] = "5"
		}
	default:
		t.Error("unexpected node collection cursor")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "NodeList", "metadata": meta, "items": []any{node}})
}

func siteNodeFixtureConditions(node provider.ClusterNode) []map[string]string {
	out := []map[string]string{{"type": "Ready", "status": node.Ready}}
	for _, item := range [][2]string{
		{"MemoryPressure", node.Conditions.MemoryPressure}, {"DiskPressure", node.Conditions.DiskPressure},
		{"PIDPressure", node.Conditions.PIDPressure}, {"NetworkUnavailable", node.Conditions.NetworkUnavailable},
	} {
		if item[1] != "" {
			out = append(out, map[string]string{"type": item[0], "status": item[1]})
		}
	}
	return out
}
