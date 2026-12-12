package cloudtest

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const liveNodeFaultDirectoryEnv = "CLOUD_MANAGER_TEST_KUBERNETES_NODE_FAULT_DIRECTORY"

func TestAcceptanceLiveKubernetesSiteNodeAlerts(t *testing.T) {
	faultPath := os.Getenv(liveNodeFaultDirectoryEnv)
	if faultPath == "" {
		t.Skip("no isolated live Kubernetes node fault supervisor configured")
	}
	fixture := loadLiveKubernetesFixture(t)
	if fixture.NodeReader == "" || fixture.NodeReader == fixture.Reader.Token || fixture.NodeReader == fixture.WriterToken {
		t.Fatal("node alert acceptance requires a distinct node reader")
	}
	db, api, refresh := prepareLiveNodeAlertTest(t, fixture)
	config, received := startLiveNodeAlertReceiver(t, db)
	evaluator := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func(project string) {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+
			CASE WHEN (tenant_id,project_id)=('tenant',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
		if worked, err := evaluator.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("node alert evaluation: worked=%t, error=%v", worked, err)
		}
	}
	first := readLiveNodeAlertTarget(t, refresh())
	if first.Ready != "True" {
		t.Fatal("fault target was not Ready before the drill")
	}
	evaluate("finance")
	if len(listLiveNodeAlerts(t, api, "finance", "all")) != 0 {
		t.Fatal("healthy nodes opened an alert")
	}
	baseline := time.Now().UTC()
	resume := requestLiveNodeInterruption(t, faultPath)
	waitLiveNodeReadyCondition(t, refresh, first.UID, "Unknown")
	fault := time.Now().UTC()
	evaluate("finance")
	opened := listLiveNodeAlerts(t, api, "finance", "open")
	if len(opened) != 1 || opened[0].NodeUID != first.UID || opened[0].AssetID != fixture.Reader.IdentityUID {
		t.Fatalf("live node alert did not identify the interrupted node: %+v", opened)
	}
	evaluate("finance")
	evaluate("shared")
	if len(listLiveNodeAlerts(t, api, "shared", "all")) != 0 {
		t.Fatal("node alert was available through account sharing")
	}
	alert := opened[0]
	initial := waitLiveNodeAlertDelivery(t, received, alert, "project.alert.opened", "")
	retry := waitLiveNodeAlertDelivery(t, received, alert, "project.alert.opened", "")
	if initial.ID != retry.ID || initial.PayloadSHA256 != retry.PayloadSHA256 {
		t.Fatal("live node alert retry changed the delivery identity or payload")
	}

	resume()
	waitLiveNodeReadyCondition(t, refresh, first.UID, "True")
	recovery := time.Now().UTC()
	evaluate("finance")
	resolved := listLiveNodeAlerts(t, api, "finance", "resolved")
	if len(resolved) != 1 || resolved[0].ID != alert.ID || resolved[0].NodeUID != first.UID ||
		resolved[0].ResolutionReason != "aligned" || len(listLiveNodeAlerts(t, api, "finance", "active")) != 0 {
		t.Fatalf("live node recovery did not close the original alert: %+v", resolved)
	}
	final := waitLiveNodeAlertDelivery(t, received, resolved[0], "project.alert.resolved", "aligned")
	if final.ID == initial.ID || final.Revision <= initial.Revision {
		t.Fatal("node alert recovery did not publish a new delivery and revision")
	}
	verifyLiveNodeAlertSettled(t, db, alert.ID)
	var deadline time.Time
	if err := db.QueryRowContext(t.Context(), "SELECT clock_timestamp()").Scan(&deadline); err != nil {
		t.Fatal(err)
	}
	dest, err := delivery.NewDestination(config)
	if err != nil {
		t.Fatal(err)
	}
	report, err := delivery.NewStore(db).VerifyNodeAlertDelivery(t.Context(), dest, delivery.NodeAlertManifest{
		Sink: config.ID, Tenant: config.Tenant, Project: config.Project, Account: localKubeAccount,
		Site: localKubeSite, ClusterID: fixture.Reader.IdentityUID, AlertID: alert.ID,
		Deadline: deadline, MaximumDelayMS: 30000, Opened: nodeAlertReceipt(retry), Resolved: nodeAlertReceipt(final),
	}, delivery.NodeAlertWindow{NodeUID: first.UID, BaselineAt: baseline, FailureAt: fault, RecoveredAt: recovery})
	if err != nil || !report.Passed {
		t.Fatalf("live node alert receipts did not reconcile: issue=%s, error=%v", report.Issue, err)
	}
	t.Logf("verified live node Ready transition and signed delivery on %s", fixture.GitVersion)
}

func prepareLiveNodeAlertTest(t *testing.T, fixture liveKubernetesFixture) (*sql.DB, http.Handler, func() inventory.ClusterNodesPage) {
	t.Helper()
	db, api := setupBillingSummary(t)
	const ref = "site/acceptance-node-alert"
	dir := t.TempDir()
	path := filepath.Join(dir, "site.json")
	profile := cloud.KubernetesSiteProfile{Ref: ref, Site: localKubeSite, Name: "K3s node alert acceptance",
		CredentialRevision: 2, Config: fixture.Reader, NodeReader: filepath.Join(dir, "node-reader.json")}
	remote, ok := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	if !ok {
		t.Fatal("invalid fixture identity")
	}
	saveWorkloadProfile(t, path, profile)
	saveWorkloadProfile(t, profile.NodeReader, cloud.SiteNodeProfile{CloudIdentity: remote, CredentialRevision: 2, Token: fixture.NodeReader})
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"`+localKubeAccount+`","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"}} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	var observedVersion string
	err := db.QueryRowContext(t.Context(), `SELECT o.kubernetes_cluster->>'version'
		FROM cmp_inventory_scopes AS s JOIN cmp_inventory_objects AS o USING (scope_id)
		WHERE (s.tenant_id,s.account_id,s.region,s.kind,o.external_id)=('tenant',$1,$2,'kubernetes-cluster',$3)`,
		localKubeAccount, localKubeSite, profile.IdentityUID).Scan(&observedVersion)
	if err != nil || observedVersion != fixture.GitVersion {
		t.Fatalf("inventory did not observe the approved live API Server version: %v", err)
	}
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	body := fmt.Sprintf(`{"kind":"kubernetes-nodes","region":%q,"target_id":%q,"interval_seconds":600,"enabled":true}`, profile.Site, profile.IdentityUID)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, siteWriteAccountPath+"/inventory-schedules", summaryAdmin, "", body, http.StatusCreated))
	profiles := map[string]string{ref: path}
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, profiles, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	target := strings.Replace(siteWorkloadURL(profile.IdentityUID), "/workloads?", "/nodes?", 1)
	return db, api, func() inventory.ClusterNodesPage {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		waitSiteScheduleOutcome(t, db, schedule.ID, "success")
		var page inventory.ClusterNodesPage
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, target, summaryViewer, "", "", http.StatusOK), &page)
		return page
	}
}

func requestLiveNodeInterruption(t *testing.T, path string) func() {
	t.Helper()
	if !filepath.IsAbs(path) {
		t.Fatal("fault supervisor directory must have an absolute path")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	info, err := root.Stat(".")
	if err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatal("fault supervisor directory must be private")
	}
	write := func(name string) error {
		marker, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		return marker.Close()
	}
	if err := write("interrupt-agent"); err != nil {
		t.Fatal(err)
	}
	resume := sync.OnceFunc(func() {
		if err := write("restore-agent"); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(resume)
	return resume
}

func readLiveNodeAlertTarget(t *testing.T, page inventory.ClusterNodesPage) provider.ClusterNode {
	t.Helper()
	control := slices.IndexFunc(page.Nodes, func(node provider.ClusterNode) bool { return node.Name == liveKubernetesNode })
	agent := slices.IndexFunc(page.Nodes, func(node provider.ClusterNode) bool { return node.Name == liveKubernetesDrainDestination })
	if page.Snapshot == "" || len(page.Nodes) != 2 || control < 0 || agent < 0 || page.Nodes[control].Ready != "True" {
		t.Fatal("live node alert acceptance requires two dedicated nodes with the control plane Ready")
	}
	return page.Nodes[agent]
}

func waitLiveNodeReadyCondition(t *testing.T, refresh func() inventory.ClusterNodesPage, uid, expected string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		node := readLiveNodeAlertTarget(t, refresh())
		if node.UID != uid {
			t.Fatal("fault drill replaced the node UID")
		}
		if node.Ready == expected {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for live node Ready=%s, last state %s: %v", expected, node.Ready, ctx.Err())
		case <-tick.C:
		}
	}
}

func listLiveNodeAlerts(t *testing.T, api http.Handler, project, state string) []alerts.Alert {
	t.Helper()
	target := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1) + "/alerts?rule=" + alerts.KubernetesNodeNotReadyRule + "&status=" + state
	var page alerts.Page
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, target, summaryAdmin, "", "", http.StatusOK), &page)
	return page.Items
}
