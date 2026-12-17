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

func TestAcceptanceArchiveDiagnostics(t *testing.T) {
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
	seq := int64(0)
	report := func(items ...localruntime.Resource) {
		t.Helper()
		seq++
		send("PUT", diagnosticsSite+"/observation", "agent", workspaceJSON(t, localruntime.Report{Sequence: seq, Resources: &items}), 200, nil)
	}
	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func() {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project' THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
		if worked, err := controller.EvaluateNext(t.Context()); err != nil || !worked {
			t.Fatalf("告警评估失败 %t %v", worked, err)
		}
	}
	now := time.Now().UTC().Add(-time.Minute)
	mysql := (*mysqlArchiveAlertResources("orders", "observed", 300, 120, &delivery.MySQLArchiveHealth{Health: "failed", State: "failed", CheckedAt: now}))[0]
	pg := postgresWALAlertResource("orders", &delivery.PostgresWALHealth{State: "failed", CheckedAt: now, LastFailedAt: &now})
	report(mysql, pg)
	report(mysql, pg)
	evaluate()
	old := now.Add(-time.Second)
	late := (*mysqlArchiveAlertResources("orders", "observed", 300, 120, &delivery.MySQLArchiveHealth{Health: "healthy", State: "caught_up", CheckedAt: old, LastCaughtUpAt: old}))[0]
	report(late, pg)
	evaluate()
	const myRoute = diagnosticsRoute + "?archive_resource=mysql-binlog-archive%2Forders"
	const pgRoute = diagnosticsRoute + "?archive_resource=postgres-wal-archive%2Forders"
	var page localruntime.DiagnosticTimelinePage
	send("GET", myRoute, "viewer", "", 200, &page)
	if len(page.Items) != 3 || page.Items[0].Code != "archive_older_sample" || page.Items[1].Code != "opened" || page.Items[2].State != "failed" {
		t.Fatalf("旧样本或重复采集异常 %+v", page.Items)
	}
	report([]localruntime.Resource{}...)
	evaluate()
	for route, kind := range map[string]string{myRoute: mysql.Kind, pgRoute: pg.Kind} {
		send("GET", route, "viewer", "", 200, &page)
		if len(page.Items) < 4 || page.Items[0].State != "monitoring_ended" || page.Items[1].Code != "archive_removed" {
			t.Fatalf("未记录归档停止上报 %+v", page.Items)
		}
		rule := "local_mysql_binlog_archive_unhealthy"
		if kind == pg.Kind {
			rule = "local_postgres_wal_archive_unhealthy"
		}
		for _, event := range page.Items {
			if !(event.Source == "alert" && event.Context == rule && event.Subject == "site/orders" || event.Source == "archive" && event.Context == kind && event.Subject == "orders") {
				t.Fatalf("混入无关事件 %+v", event)
			}
		}
		send("GET", route+"&source=alert", "viewer", "", 200, &page)
		if len(page.Items) != 2 || page.Items[1].State != "failed" {
			t.Fatal("告警筛选错误")
		}
	}
	for _, value := range []string{"orders", "mysql-binlog-archive/", "mysql-binlog-archive/orders/x", "mysql-binlog-archive/orders&source=protection", "mysql-binlog-archive/orders&protection_schedule=orders", "postgres-wal-archive/orders&host_resource=node"} {
		send("GET", diagnosticsRoute+"?archive_resource="+value, "viewer", "", 400, nil)
	}
	for i := range 51 {
		status := "missing"
		if i%2 == 1 {
			status = "unreadable"
		}
		report((*mysqlArchiveAlertResources("orders", status, 300, 120, nil))[0])
	}
	var first, next localruntime.DiagnosticTimelinePage
	send("GET", myRoute+"&source=archive", "viewer", "", 200, &first)
	if len(first.Items) != 50 || first.Next == "" {
		t.Fatal("未生成归档分页游标")
	}
	after := "&source=archive&after=" + url.QueryEscape(first.Next)
	send("GET", myRoute+after, "viewer", "", 200, &next)
	if len(next.Items) != 4 || !first.AsOf.Equal(next.AsOf) || next.Next != "" {
		t.Fatalf("归档翻页不一致 %+v", next)
	}
	send("GET", pgRoute+after, "viewer", "", 400, nil)

	// 两种引擎恢复后必须在各自的告警上显示恢复，而非停止监控。
	evaluate()
	at := now.Add(30 * time.Second)
	healthy := (*mysqlArchiveAlertResources("orders", "observed", 300, 120, &delivery.MySQLArchiveHealth{Health: "healthy", State: "caught_up", CheckedAt: at, LastCaughtUpAt: at}))[0]
	walFailed := postgresWALAlertResource("orders", &delivery.PostgresWALHealth{State: "failed", CheckedAt: at, LastFailedAt: &at})
	report(healthy, walFailed)
	evaluate()
	fresh := time.Now().UTC()
	healthy.MySQLArchive.Report.CheckedAt = fresh
	healthy.MySQLArchive.Report.LastCaughtUpAt = fresh
	report(healthy, postgresWALAlertResource("orders", &delivery.PostgresWALHealth{State: "healthy", CheckedAt: fresh, LastArchivedAt: &fresh}))
	evaluate()
	for route, trigger := range map[string]string{myRoute: "missing", pgRoute: "failed"} {
		send("GET", route+"&source=alert", "viewer", "", 200, &page)
		if len(page.Items) != 4 || page.Items[0].State != "aligned" || page.Items[1].State != trigger {
			t.Fatalf("未关联归档恢复 %+v", page.Items)
		}
	}
}
