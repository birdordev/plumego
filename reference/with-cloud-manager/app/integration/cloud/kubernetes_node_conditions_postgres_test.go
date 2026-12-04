package cloudtest

import (
	"maps"
	"net/http"
	"strings"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceKubernetesSiteNodeConditionAlerts(t *testing.T) {
	db, api, fixture, scheduleID := prepareKubernetesSiteNodeAlertFixture(t)
	evaluate := func(project string) {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+
			CASE WHEN (tenant_id,project_id)=('tenant',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
		store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
		if worked, err := store.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("evaluate node conditions: worked=%t, error=%v", worked, err)
		}
	}
	observe := func(uid, ready string, conditions provider.NodeConditions) {
		t.Helper()
		fixture.secondNode.Store(&provider.ClusterNode{UID: uid, Name: "agent-a", Ready: ready, Conditions: conditions})
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL
			WHERE schedule_id=$1::bigint`, scheduleID)
		waitSiteScheduleOutcome(t, db, scheduleID, "success")
		evaluate("finance")
	}
	agentAlerts := func(uid string) map[string]string {
		t.Helper()
		items := listNodeConditionAlerts(t, api, "finance", "active")
		result := make(map[string]string)
		for _, alert := range items {
			if alert.NodeUID != uid {
				continue
			}
			if alert.AssetID != "anchor-uid" || alert.ResourceKind != "kubernetes-cluster" ||
				!strings.HasSuffix(alert.SubjectID, "/"+uid+"/"+alert.SourceStatus) || result[alert.SourceStatus] != "" {
				t.Fatalf("invalid condition alert identity: %+v", alert)
			}
			result[alert.SourceStatus] = alert.ID
		}
		return result
	}
	observe("uid-agent", "True", provider.NodeConditions{MemoryPressure: "True", DiskPressure: "True", PIDPressure: "True", NetworkUnavailable: "True"})
	opened := agentAlerts("uid-agent")
	if len(opened) != 4 {
		t.Fatalf("expected four independent conditions: %v", opened)
	}
	evaluate("shared")
	if len(listNodeConditionAlerts(t, api, "shared", "all")) != 0 {
		t.Fatal("shared project saw condition alarms")
	}
	evaluate("finance")
	if !maps.Equal(agentAlerts("uid-agent"), opened) {
		t.Fatal("evaluation duplicated current condition alarms")
	}

	observe("uid-agent", "True", provider.NodeConditions{MemoryPressure: "Unknown", PIDPressure: "False", NetworkUnavailable: "True"})
	want := maps.Clone(opened)
	delete(want, "pid_pressure")
	if !maps.Equal(agentAlerts("uid-agent"), want) ||
		!hasAlertResolution(listNodeConditionAlerts(t, api, "finance", "resolved"), opened["pid_pressure"], "aligned") {
		t.Fatal("missing or unknown evidence closed an alarm or confirmed recovery was missed")
	}
	observe("uid-agent", "Unknown", provider.NodeConditions{MemoryPressure: "False", NetworkUnavailable: "True"})
	if !maps.Equal(agentAlerts("uid-agent"), want) {
		t.Fatal("an unreachable node cleared a pressure alarm")
	}
	observe("new-agent-uid", "True", provider.NodeConditions{NetworkUnavailable: "True"})
	closed := listNodeConditionAlerts(t, api, "finance", "resolved")
	newAgent := agentAlerts("new-agent-uid")
	if len(agentAlerts("uid-agent")) != 0 || len(newAgent) != 1 || newAgent["network_unavailable"] == "" ||
		newAgent["network_unavailable"] == opened["network_unavailable"] {
		t.Fatal("replacement node inherited the prior node's alarm")
	}
	for _, id := range want {
		if !hasAlertResolution(closed, id, "monitoring_ended") {
			t.Fatal("the replaced node has an alarm without monitoring-end evidence")
		}
	}
	var sent int
	err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_operation_event_outbox
		WHERE sink_id='kube-owner' AND event_type='project.alert.resolved' AND alert_id=$1::uuid
		  AND convert_from(body,'UTF8')::jsonb @> '{"rule":"kubernetes_node_condition","source_status":"pid_pressure","resolution_reason":"aligned"}'`,
		opened["pid_pressure"]).Scan(&sent)
	if err != nil || sent != 1 {
		t.Fatalf("condition recovery notification count=%d: %v", sent, err)
	}
}

func listNodeConditionAlerts(t *testing.T, api http.Handler, project, state string) []alerts.Alert {
	t.Helper()
	path := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1) + "/alerts?rule=" + alerts.KubernetesNodeConditionRule + "&status=" + state
	var page alerts.Page
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path, summaryAdmin, "", "", http.StatusOK), &page)
	return page.Items
}
