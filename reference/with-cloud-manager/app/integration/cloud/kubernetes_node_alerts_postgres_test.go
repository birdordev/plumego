package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceKubernetesSiteNodeAlerts(t *testing.T) {
	db, api, fixture, scheduleID := prepareKubernetesSiteNodeAlertFixture(t)

	const rule = alerts.KubernetesNodeNotReadyRule
	evaluator := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	due := func(project string) {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+
			CASE WHEN (tenant_id,project_id)=('tenant',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
	}
	evaluate := func(project string) {
		t.Helper()
		due(project)
		if worked, err := evaluator.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("evaluate node health: worked=%t, err=%v", worked, err)
		}
	}
	list := func(project, state string) []alerts.Alert {
		t.Helper()
		target := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1) + "/alerts?rule=" + rule + "&status=" + state
		response := scheduleResponse(t, api, http.MethodGet, target, summaryAdmin, "", "", http.StatusOK)
		var page alerts.Page
		testsupport.DecodeProjectData(t, response, &page)
		for _, private := range []string{nodeBearer, "fixture-private-node-address", "fixture-private-label", "fixture-condition-detail"} {
			if strings.Contains(response.Body.String(), private) {
				t.Fatal("node alert included private upstream fields")
			}
		}
		return page.Items
	}
	active := func(uid string) alerts.Alert {
		t.Helper()
		items := list("finance", "active")
		if len(items) != 1 || items[0].NodeUID != uid || items[0].AssetID != "anchor-uid" ||
			items[0].ResourceKind != "kubernetes-cluster" || items[0].SourceStatus != "not_ready" {
			t.Fatalf("incorrect active node alert: %+v", items)
		}
		return items[0]
	}
	observe := func(uid, ready, outcome string) {
		t.Helper()
		fixture.secondNode.Store(&provider.ClusterNode{UID: uid, Name: "agent-a", Ready: ready})
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, scheduleID)
		waitSiteScheduleOutcome(t, db, scheduleID, outcome)
	}

	const reject = `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_node_event
		CHECK (convert_from(body,'UTF8')::jsonb->>'rule'<>'kubernetes_node_not_ready') NOT VALID`
	const restore = "ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_node_event"
	execBillingSummary(t, db, reject)
	due("finance")
	if worked, err := evaluator.EvaluateNext(t.Context()); worked || err == nil || len(list("finance", "all")) != 0 {
		t.Fatal("notification failure did not roll back the new node alert")
	}
	execBillingSummary(t, db, restore)
	runConcurrentProjectEvaluators(t, evaluator)
	open := active("uid-agent")
	evaluate("shared")
	if got := list("shared", "all"); len(got) > 0 {
		t.Fatal("a shared account exposed specific node alerts")
	}
	other := strings.Replace(projectBudgetRoot, "/tenants/tenant/", "/tenants/foreign/", 1)
	scheduleResponse(t, api, http.MethodGet, other+"/alerts?rule="+rule, summaryAdmin, "", "", http.StatusForbidden)

	observe("uid-agent", "False", "success")
	evaluate("finance")
	if active("uid-agent").ID != open.ID {
		t.Fatal("an active incident changed when Unknown became False")
	}
	fixture.inconsistent.Store(true)
	observe("uid-agent", "True", "failure")
	evaluate("finance")
	if active("uid-agent").ID != open.ID {
		t.Fatal("an incomplete collection resolved the incident")
	}
	fixture.inconsistent.Store(false)
	observe("uid-agent", "True", "success")
	execBillingSummary(t, db, `UPDATE cmp_cluster_nodes SET refresh_started_at=refresh_started_at-interval '1 hour',observed_at=observed_at-interval '1 hour'`)
	evaluate("finance")
	if active("uid-agent").ID != open.ID {
		t.Fatal("stale health resolved the incident")
	}
	observe("uid-agent", "True", "success")
	evaluate("finance")
	closed := list("finance", "resolved")
	if len(closed) != 1 || closed[0].ID != open.ID || closed[0].ResolutionReason != "aligned" || len(list("finance", "active")) != 0 {
		t.Fatalf("new Ready condition did not resolve the same incident: %+v", closed)
	}
	observe("uid-agent", "False", "success")
	evaluate("finance")
	old := active("uid-agent")
	observe("replacement-uid", "False", "success")
	evaluate("finance")
	replacement := active("replacement-uid")
	if replacement.ID == old.ID || !hasAlertResolution(list("finance", "resolved"), old.ID, "monitoring_ended") {
		t.Fatal("same-name node replacement inherited the old incident")
	}
	observe("replacement-uid", "True", "success")
	execBillingSummary(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('tenant','dev-kube')`)
	evaluate("finance")
	if active("replacement-uid").ID != replacement.ID {
		t.Fatal("an old credential revision resolved the incident")
	}
	checkNodeAlertDelivery(t, db, api, replacement)
}

func prepareKubernetesSiteNodeAlertFixture(t *testing.T) (*sql.DB, http.Handler, *siteNodeFixture, string) {
	t.Helper()
	db, api := setupBillingSummary(t)
	const ref = "fixture/site-node-alerts"
	fixture := &siteNodeFixture{}
	kubernetesAPI := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	profile, path := saveLocalKubernetesFixture(t, ref, kubernetesAPI)
	profile.NodeReader = filepath.Join(filepath.Dir(path), "nodes.json")
	saveWorkloadProfile(t, path, profile)
	saveWorkloadProfile(t, profile.NodeReader, cloud.SiteNodeProfile{CloudIdentity: "kubernetes-site:anchor-uid:dev-local",
		CredentialRevision: 2, Token: nodeBearer})
	accounts := projectBudgetRoot + "/cloud-accounts"
	scheduleResponse(t, api, http.MethodPost, accounts, summaryAdmin, "",
		`{"id":"dev-kube","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{
		{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"},
	} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared');
		INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts) VALUES
		('kube-owner','tenant','finance',decode(repeat('71',32),'hex'),true),
		('kube-shared','tenant','shared',decode(repeat('72',32),'hex'),true)`)
	const plan = `{"kind":"kubernetes-nodes","region":"dev-local","target_id":"anchor-uid","enabled":true,"interval_seconds":60}`
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, accounts+"/dev-kube/inventory-schedules",
		summaryAdmin, "", plan, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	return db, api, fixture, schedule.ID
}

func checkNodeAlertDelivery(t *testing.T, db *sql.DB, api http.Handler, expected alerts.Alert) {
	t.Helper()
	var opened, resolved, misplaced, audit int
	err := db.QueryRowContext(t.Context(), `WITH alerts AS (
		SELECT sink_id,event_type,convert_from(body,'UTF8')::jsonb AS body FROM cmp_operation_event_outbox
	), node_alerts AS (SELECT * FROM alerts WHERE body->>'rule'='kubernetes_node_not_ready')
	SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),
		count(*) FILTER (WHERE event_type='project.alert.resolved'),
		count(*) FILTER (WHERE sink_id<>'kube-owner' OR body->>'asset_id' IS DISTINCT FROM 'anchor-uid'
		    OR body->>'subject_id' NOT LIKE '%/anchor-uid/%'),
		(SELECT count(*) FROM cmp_project_audit WHERE category='alert' AND outcome='kubernetes_node_not_ready')
	FROM node_alerts`).Scan(&opened, &resolved, &misplaced, &audit)
	if err != nil || opened != 3 || resolved != 2 || misplaced != 0 || audit != 5 {
		t.Fatalf("node alert delivery opened=%d, resolved=%d, misplaced=%d, audit=%d: %v", opened, resolved, misplaced, audit, err)
	}
	server := httptest.NewTLSServer(api)
	defer server.Close()
	var output bytes.Buffer
	err = commands.RunAlertsClient(t.Context(), []string{"get", "tenant", "finance", expected.ID},
		server.URL, summaryViewer, &output, server.Client().Transport)
	var found alerts.Alert
	if err != nil || json.Unmarshal(output.Bytes(), &found) != nil || found.NodeUID != expected.NodeUID || found.AssetID != expected.AssetID {
		t.Fatalf("node alert CLI did not return the correct target: %s, %v", &output, err)
	}
}
