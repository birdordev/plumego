package cloudtest

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
)

func TestAcceptanceRedfishChassisAlerts(t *testing.T) {
	const fan = alerts.BareMetalFanHealthRule
	const supply = alerts.BareMetalPowerSupplyHealthRule
	db, api := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab','rack','compute','redfish',$1,'private/rack-chassis','read_only')`, "redfish:"+powerBMC+":lab")
	execFreshness(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','rack','shared');
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds)
		VALUES ('lab','rack','lab','bare-metal',300)`)
	observe := redfishChassisAlertFixture(t, db, false)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	received := startRedfishAlertReceiver(t, db, privateChassisSerial, fan, supply)
	evaluate := func(project string) {
		t.Helper()
		dueHardwareAlert(t, db, project)
		if worked, err := store.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("评估机箱告警失败，worked=%t，错误 %v", worked, err)
		}
	}
	list := func(project, rule, state string) []alerts.Alert {
		t.Helper()
		url := hardwareAlertRoot + project + "/alerts?rule=" + rule + "&status=" + state
		response := scheduleResponse(t, api, http.MethodGet, url, freshnessToken, "", "", http.StatusOK)
		if bytes.Contains(response.Body.Bytes(), []byte(privateChassisSerial)) {
			t.Fatal("告警响应泄露了机箱组件标识")
		}
		var page alerts.Page
		testsupport.DecodeProjectData(t, response, &page)
		return page.Items
	}
	active := func(rule, severity string) alerts.Alert {
		t.Helper()
		items := list("compute", rule, "active")
		if len(items) != 1 || items[0].Rule != rule || items[0].SourceStatus != severity || items[0].AssetID != powerSystem ||
			items[0].ResourceKind != "bare-metal" || items[0].Account != "rack" {
			t.Fatalf("预期裸金属资产有一条 %s 的 %s 告警，实际 %+v", severity, rule, items)
		}
		return items[0]
	}
	closed := func(rule string) []alerts.Alert { return list("compute", rule, "resolved") }

	observe(chassisAlertObservation{fans: []string{"Warning"}, supplies: []string{"Critical"}}, 1)
	evaluate("compute")
	fanWarning, supplyCritical := active(fan, "warning"), active(supply, "critical")
	if len(list("compute", "bare_metal_health", "active")) != 0 {
		t.Fatal("组件异常影响了独立的整机健康规则")
	}
	for _, item := range []alerts.Alert{fanWarning, supplyCritical} {
		checkRedfishChassisAlertCLI(t, api, item)
	}
	evaluate("compute")
	evaluate("shared")
	if active(fan, "warning").ID != fanWarning.ID || active(supply, "critical").ID != supplyCritical.ID ||
		len(list("shared", fan, "all")) != 0 || len(list("shared", supply, "all")) != 0 {
		t.Fatal("重复评估产生了新告警，或共享项目越权获得机箱告警")
	}

	observe(chassisAlertObservation{fans: []string{"OK"}, supplies: []string{"Warning"}, shared: true}, 1)
	evaluate("compute")
	if active(fan, "warning").ID != fanWarning.ID || active(supply, "critical").ID != supplyCritical.ID {
		t.Fatal("共享机箱导致已知故障被恢复或降级")
	}
	observe(chassisAlertObservation{fans: []string{"Critical"}, supplies: []string{"Warning"}, shared: true}, 1)
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_chassis_escalation
		CHECK (event_type<>'project.alert.resolved' OR convert_from(body,'UTF8')::jsonb->>'rule'<>'bare_metal_fan_health') NOT VALID`)
	dueHardwareAlert(t, db, "compute")
	if worked, err := store.EvaluateNext(t.Context()); worked || err == nil || active(fan, "warning").ID != fanWarning.ID ||
		len(closed(fan)) != 0 {
		t.Fatal("写入通知失败后，风扇告警变更未回滚")
	}
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_chassis_escalation`)
	evaluate("compute")
	fanCritical := active(fan, "critical")
	if fanCritical.ID == fanWarning.ID || !hasAlertResolution(closed(fan), fanWarning.ID, "severity_changed") ||
		active(supply, "critical").ID != supplyCritical.ID {
		t.Fatal("已确认的风扇故障未独立升级")
	}

	observe(chassisAlertObservation{fans: []string{"OK", ""}}, 1)
	evaluate("compute")
	if active(fan, "critical").ID != fanCritical.ID || active(supply, "critical").ID != supplyCritical.ID {
		t.Fatal("缺少电源模块读数或存在未知风扇读数时关闭了告警")
	}
	complete := chassisAlertObservation{fans: []string{"OK"}, supplies: []string{"Warning"}}
	observe(complete, 1)
	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=2 WHERE (tenant_id,account_id)=('lab','rack')`)
	evaluate("compute")
	if active(fan, "critical").ID != fanCritical.ID || active(supply, "critical").ID != supplyCritical.ID {
		t.Fatal("过期凭据的盘点证据改变了告警")
	}
	observe(complete, 2)
	evaluate("compute")
	supplyWarning := active(supply, "warning")
	if len(list("compute", fan, "active")) != 0 || !hasAlertResolution(closed(fan), fanCritical.ID, "aligned") ||
		!hasAlertResolution(closed(supply), supplyCritical.ID, "severity_changed") {
		t.Fatal("完整证据未独立恢复风扇告警及降级电源模块告警")
	}

	observe(chassisAlertObservation{fans: []string{"OK"}, supplies: []string{}, shared: true}, 2)
	evaluate("compute")
	if active(supply, "warning").ID != supplyWarning.ID {
		t.Fatal("来自部分机箱的空集合提前关闭了电源模块告警")
	}
	observe(chassisAlertObservation{fans: []string{"OK"}, supplies: []string{}}, 2)
	evaluate("compute")
	if len(list("compute", supply, "active")) != 0 || !hasAlertResolution(closed(supply), supplyWarning.ID, "monitoring_ended") {
		t.Fatal("确认空集合后未结束电源模块监控")
	}

	observe(chassisAlertObservation{fans: []string{"Warning"}, supplies: []string{"Critical"}}, 2)
	evaluate("compute")
	fanWarning, supplyCritical = active(fan, "warning"), active(supply, "critical")
	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET enabled=false WHERE (tenant_id,account_id,kind)=('lab','rack','bare-metal')`)
	evaluate("compute")
	fanClosed, supplyClosed := closed(fan), closed(supply)
	if len(list("compute", fan, "active")) != 0 || len(list("compute", supply, "active")) != 0 ||
		!hasAlertResolution(fanClosed, fanWarning.ID, "monitoring_ended") || !hasAlertResolution(supplyClosed, supplyCritical.ID, "monitoring_ended") ||
		len(fanClosed) != 3 || len(supplyClosed) != 3 {
		t.Fatal("停用计划后两类组件监控未结束，或产生了额外告警")
	}
	verifyRedfishAlertDeliveries(t, db, received, append(fanClosed, supplyClosed...), fan, supply)
}

func checkRedfishChassisAlertCLI(t *testing.T, api http.Handler, expected alerts.Alert) {
	t.Helper()
	server := httptest.NewServer(api)
	defer server.Close()
	var output bytes.Buffer
	err := commands.RunAlertsClient(t.Context(), []string{"list", "lab", "compute", "--rule", expected.Rule},
		server.URL, freshnessToken, &output, server.Client().Transport)
	if err != nil || !bytes.Contains(output.Bytes(), []byte(expected.ID)) || bytes.Contains(output.Bytes(), []byte(privateChassisSerial)) {
		t.Fatalf("CLI 未返回目标规则 %s 的告警，错误 %v", expected.Rule, err)
	}
}
