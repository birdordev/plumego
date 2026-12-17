package apitest

import (
	"net/url"
	"testing"
	"time"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
)

const repositoryRule = "local_repository_unhealthy"

func TestAcceptanceRepositoryAlerts(t *testing.T) {
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	sequence := int64(0)
	now := time.Now().UTC().Add(-10 * time.Minute)
	audit := &delivery.ProtectionAudit{Schedule: "nightly", State: "complete", CheckedAt: now}
	report := func() {
		t.Helper()
		sequence++
		resources := protectionAlertResources("waiting", nil)
		(*resources)[0].Protection.Audit = audit
		send("PUT", diagnosticsSite+"/observation", "agent", workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: resources}), 200, nil)
	}
	check := func(total int, open ...string) {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project'
 THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
		if worked, err := controller.EvaluateNext(t.Context()); err != nil || !worked {
			t.Fatalf("评估失败 %t %v", worked, err)
		}
		var page alerts.Page
		send("GET", "/v1/tenants/tenant/projects/project/alerts?rule="+repositoryRule+"&status=all", "viewer", "", 200, &page)
		if len(page.Items) != total {
			t.Fatalf("告警数量异常 %+v", page.Items)
		}
		expected := map[string]bool{}
		for _, r := range open {
			expected[r] = true
		}
		for _, item := range page.Items {
			if item.SubjectID != "site/nightly/"+item.SourceStatus {
				t.Fatalf("异常范围 %+v", item)
			}
			if item.Status == "open" {
				if !expected[item.SourceStatus] {
					t.Fatalf("多余告警 %+v", item)
				}
				delete(expected, item.SourceStatus)
			} else if item.ResolutionReason != "aligned" && item.ResolutionReason != "monitoring_ended" {
				t.Fatalf("结案原因异常 %+v", item)
			}
		}
		if len(expected) != 0 {
			t.Fatalf("缺少告警 %v", expected)
		}
	}
	full := &delivery.ProtectionAuditUsage{Snapshots: 1, MaxSnapshots: 1, MaxBytes: 1 << 60, Published: 1<<60 - 2, Staged: 1, Retired: 1, Retention: true, Unresolved: 1, Unverified: 1, Blocked: 1}
	audit.Usage = full
	all := []string{"snapshot_count", "snapshot_bytes", "protection_blocked", "unverified", "reclaim_blocked"}
	report()
	check(5, all...)
	check(5, all...)
	audit.State, audit.Usage, audit.CheckedAt = "failed", nil, now.Add(time.Minute)
	report()
	check(6, append(all, "audit_failed")...)
	audit.State = "running"
	report()
	check(6, append(all, "audit_failed")...)
	audit.State, audit.Usage, audit.CheckedAt = "complete", &delivery.ProtectionAuditUsage{Retention: true}, now.Add(-time.Minute)
	report()
	check(6, append(all, "audit_failed")...)
	// 容量检查只能确认配额和检查进程恢复，不能替代完整的保留核验。
	audit.CheckedAt = now.Add(90 * time.Second)
	audit.Usage.Retention = false
	report()
	check(6, "protection_blocked", "unverified", "reclaim_blocked")
	audit.Usage.Retention = true
	audit.CheckedAt = now.Add(2 * time.Minute)
	report()
	diagnosticExec(t, db, `UPDATE cmp_local_connectors SET observed_at=statement_timestamp()-interval '2 minutes' WHERE connector_id='site'`)
	check(6, "protection_blocked", "unverified", "reclaim_blocked")
	report()
	check(6)
	audit.CheckedAt, audit.Usage = now, full
	report()
	check(6)
	audit.CheckedAt, audit.Usage = now.Add(-25*time.Hour), &delivery.ProtectionAuditUsage{}
	report()
	check(7, "audit_stale")
	audit.CheckedAt = now.Add(3 * time.Minute)
	report()
	check(7)
	audit.CheckedAt = now.Add(-25 * time.Hour)
	report()
	check(7)
	audit.CheckedAt, audit.State, audit.Usage = now.Add(4*time.Minute), "failed", nil
	report()
	check(8, "audit_failed")
	audit = nil
	report()
	check(8)
	var timeline localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &timeline)
	count := 0
	for _, item := range timeline.Items {
		if item.Context == repositoryRule {
			if item.State == "monitoring_ended" && item.Subject != "site/nightly/audit_failed" {
				t.Fatal("错误停止了其他仓库检查")
			}
			count++
		}
	}
	if count != 16 {
		t.Fatalf("缺少诊断事件 %d", count)
	}
	const route = diagnosticsRoute + "?protection_schedule=nightly"
	send("GET", route, "viewer", "", 200, &timeline)
	codes := map[string]int{}
	for _, e := range timeline.Items {
		switch e.Source {
		case "alert":
			if e.Context != repositoryRule {
				t.Fatalf("意外告警 %+v", e)
			}
		case "protection":
			if e.Subject != "nightly" || e.Context != "" {
				t.Fatalf("意外计划 %+v", e)
			}
		default:
			t.Fatalf("无关事件 %+v", e)
		}
		codes[e.Code]++
	}
	if codes["opened"] != 8 || codes["resolved"] != 8 || codes["schedule_status"] != 1 ||
		codes["audit_removed"] != 1 || codes["repository_check"] != 11 {
		t.Fatalf("事件去重或关联失败 %+v", codes)
	}
	for _, suffix := range []string{"&source=host", "&traffic_site=nightly", "&certificate_source=nightly", "&host_resource=x", "&protection_schedule=nightly"} {
		send("GET", route+suffix, "viewer", "", 400, nil)
	}
	send("GET", diagnosticsRoute+"?protection_schedule=nightly%2Ftest", "viewer", "", 400, nil)
	send("GET", diagnosticsRoute+"?protection_schedule=night", "viewer", "", 200, &timeline)
	if len(timeline.Items) != 0 {
		t.Fatal("计划前缀不应匹配")
	}
	empty := []localruntime.Resource{}
	sequence++
	send("PUT", diagnosticsSite+"/observation", "agent", workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: &empty}), 200, nil)
	send("GET", route+"&source=protection", "viewer", "", 200, &timeline)
	if len(timeline.Items) == 0 || timeline.Items[0].Code != "schedule_removed" {
		t.Fatalf("计划移除事件缺失 %+v", timeline.Items)
	}
	for i := range 51 {
		audit = &delivery.ProtectionAudit{Schedule: "nightly", State: "failed", CheckedAt: now.Add(time.Duration(i) * time.Second)}
		report()
	}
	var first, second localruntime.DiagnosticTimelinePage
	send("GET", route+"&source=protection", "viewer", "", 200, &first)
	if len(first.Items) != 50 || first.Next == "" {
		t.Fatal("缺少后续游标")
	}
	after := "&after=" + url.QueryEscape(first.Next)
	send("GET", route+"&source=protection"+after, "viewer", "", 200, &second)
	if len(second.Items) != 16 || second.Next != "" || !first.AsOf.Equal(second.AsOf) {
		t.Fatalf("分页不一致 %d", len(second.Items))
	}
	send("GET", diagnosticsRoute+"?protection_schedule=other&source=protection"+after, "viewer", "", 400, nil)
	send("GET", route+after, "viewer", "", 400, nil)
}
