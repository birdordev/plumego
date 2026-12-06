package cloudtest

import (
	"database/sql"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/provider/redfish"
)

const processorAlertCredential = "private/rack-processors"

type processorAlertObservation struct {
	count   *int
	members []string
}

func TestAcceptanceRedfishProcessorAlerts(t *testing.T) {
	const rule = alerts.BareMetalProcessorHealthRule
	db, api := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab','rack','compute','redfish',$1,$2,'read_only')`, "redfish:"+powerBMC+":lab", processorAlertCredential)
	execFreshness(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','rack','shared');
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds) VALUES ('lab','rack','lab','bare-metal',300)`)
	scan := redfishProcessorAlertFixture(t, db)
	events := startRedfishAlertReceiver(t, db, "private-processor-serial", rule)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func(project string) {
		t.Helper()
		dueHardwareAlert(t, db, project)
		if worked, err := store.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("评估 CPU 告警失败，已领取=%t，错误=%v", worked, err)
		}
	}
	observe := func(count *int, members ...string) {
		t.Helper()
		scan(processorAlertObservation{count: count, members: members})
		evaluate("compute")
	}
	list := func(project, status string) []alerts.Alert {
		t.Helper()
		response := scheduleResponse(t, api, http.MethodGet, hardwareAlertRoot+project+"/alerts?rule="+rule+"&status="+status,
			freshnessToken, "", "", http.StatusOK)
		if strings.Contains(response.Body.String(), "private-processor-serial") || strings.Contains(response.Body.String(), "/redfish/v1/") {
			t.Fatal("告警返回了 BMC 路径或处理器序列号")
		}
		var page alerts.Page
		testsupport.DecodeProjectData(t, response, &page)
		return page.Items
	}
	active := func(severity string) alerts.Alert {
		t.Helper()
		items := list("compute", "active")
		if len(items) != 1 || items[0].SourceStatus != severity || items[0].AssetID != powerSystem || items[0].ResourceKind != "bare-metal" {
			t.Fatalf("期望一条 %s CPU 告警，收到 %+v", severity, items)
		}
		return items[0]
	}

	observe(new(1), "OK", "gpu", "absent")
	if len(list("compute", "all")) != 0 {
		t.Fatal("非 CPU 故障触发了 CPU 告警")
	}
	scan(processorAlertObservation{members: []string{"Warning", "unclassified"}})
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_processor_alert
		CHECK (convert_from(body,'UTF8')::jsonb->>'rule'<>'bare_metal_processor_health') NOT VALID`)
	dueHardwareAlert(t, db, "compute")
	if worked, err := store.EvaluateNext(t.Context()); worked || err == nil || len(list("compute", "all")) != 0 {
		t.Fatal("通知写入失败后仍保留了 CPU 告警")
	}
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_processor_alert`)
	runConcurrentProjectEvaluators(t, store)
	warning := active("warning")
	checkRedfishChassisAlertCLI(t, api, warning)
	evaluate("compute")
	evaluate("shared")
	if active("warning").ID != warning.ID || len(list("shared", "all")) != 0 {
		t.Fatal("重复评估或共享项目产生了多余告警")
	}
	observe(new(2), "Warning", "Critical")
	critical := active("critical")
	if !hasAlertResolution(list("compute", "resolved"), warning.ID, "severity_changed") {
		t.Fatal("严重故障没有替代原告警")
	}
	for _, incomplete := range []processorAlertObservation{
		{count: new(2), members: []string{"Warning", "unclassified"}},
		{count: new(2), members: []string{"OK", ""}},
		{count: new(3), members: []string{"OK", "OK", "gpu"}},
		{count: new(3), members: []string{"Warning", "OK"}},
		{},
	} {
		scan(incomplete)
		evaluate("compute")
		if active("critical").ID != critical.ID {
			t.Fatalf("覆盖不足的观测改变了严重告警：%+v", incomplete.members)
		}
	}
	observe(new(2), "Warning", "OK", "gpu")
	warning = active("warning")
	if !hasAlertResolution(list("compute", "resolved"), critical.ID, "severity_changed") {
		t.Fatal("完整证据未确认严重告警降级")
	}
	observe(new(2), "OK", "OK")
	if len(list("compute", "active")) != 0 || !hasAlertResolution(list("compute", "resolved"), warning.ID, "aligned") {
		t.Fatal("健康覆盖完整后 CPU 告警没有恢复")
	}
	observe(new(1), "Critical")
	critical = active("critical")
	observe(new(1), "absent", "gpu")
	if active("critical").ID != critical.ID {
		t.Fatal("CPU 总数不符时提前结束了监控")
	}
	observe(new(0), "absent", "gpu")
	closed := list("compute", "resolved")
	if len(list("compute", "active")) != 0 || len(closed) != 4 || !hasAlertResolution(closed, critical.ID, "monitoring_ended") {
		t.Fatal("确认无在位 CPU 后没有结束监控")
	}
	verifyRedfishAlertDeliveries(t, db, events, closed, rule)
}

func redfishProcessorAlertFixture(t *testing.T, db *sql.DB) func(processorAlertObservation) {
	t.Helper()
	const collection = powerSystemPath + "/Processors"
	var current atomic.Pointer[processorAlertObservation]
	base := &redfishPowerFixture{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != powerSystemPath && r.URL.Path != collection && !strings.HasPrefix(r.URL.Path, collection+"/") {
			base.serve(t, w, r)
			return
		}
		if user, password, ok := r.BasicAuth(); !ok || user != "reader" || password != "fake-password" || r.Method != http.MethodGet {
			t.Error("收到与只读处理器盘点不符的请求")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		observation := current.Load()
		link := func(path string) map[string]string { return map[string]string{"@odata.id": path} }
		switch r.URL.Path {
		case powerSystemPath:
			body := map[string]any{"@odata.id": powerSystemPath, "UUID": powerSystem, "Name": "Rack server", "SystemType": "Physical", "PowerState": "On"}
			if observation.count != nil {
				body["ProcessorSummary"] = map[string]int{"Count": *observation.count}
			}
			if observation.members != nil {
				body["Processors"] = link(collection)
			}
			base.respond(t, w, body)
		case collection:
			members := make([]map[string]string, len(observation.members))
			for i := range members {
				members[i] = link(collection + "/" + string(rune('a'+i)))
			}
			base.respond(t, w, map[string]any{"@odata.id": collection, "@odata.type": "#ProcessorCollection.ProcessorCollection",
				"Members": members, "Members@odata.count": len(members)})
		default:
			id := strings.TrimPrefix(r.URL.Path, collection+"/")
			if len(id) != 1 || id[0] < 'a' || int(id[0]-'a') >= len(observation.members) {
				http.NotFound(w, r)
				return
			}
			index := int(id[0] - 'a')
			health := observation.members[index]
			kind, state := "CPU", "Enabled"
			switch health {
			case "unclassified":
				state, health = "Unknown", ""
			case "absent":
				state, health = "Absent", ""
			case "gpu":
				kind, health = "GPU", "Critical"
			}
			_, _ = io.WriteString(w, processorSiteFixtureMember(r.URL.Path, kind, state, health, fmt.Sprintf("Socket %d", index)))
		}
	}))
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "redfish-processor-alerts.json")
	saveWorkloadProfile(t, path, cloud.RedfishProfile{Ref: processorAlertCredential, CredentialRevision: 1, Config: redfish.Config{
		Endpoint: server.URL, Site: "lab", UUID: powerBMC, User: "reader", Password: "fake-password", InventoryProcessors: true,
		CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
	}})
	return func(observation processorAlertObservation) {
		t.Helper()
		current.Store(&observation)
		if err := cloud.RunRedfish(t.Context(), db, []string{"scan-redfish", "lab", "rack", "lab", "bare-metal"}, path, nil); err != nil {
			t.Fatal(err)
		}
	}
}
