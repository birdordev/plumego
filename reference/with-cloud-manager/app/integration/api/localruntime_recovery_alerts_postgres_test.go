package apitest

import (
	"context"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	dispatch "with-cloud-manager/internal/delivery"
	"with-cloud-manager/migrations"
)

func TestAcceptanceRecoveryAlerts(t *testing.T) {
	rule := "local_recovery_objectives_unhealthy"
	const overdue = "local_recovery_overdue"
	ctx, db := t.Context(), dbtest.Open(t)
	actors := seedRecoveryLedgerActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	seedRecoveryLedgerOperations(t, db, send)
	send("PUT", "/v1/tenants/tenant/projects/project/alert-notification-groups/restores", "admin",
		workspaceJSON(t, map[string]any{"after": 0, "enabled": true, "rules": []string{rule, overdue}}), 200, nil)
	hook, reject, events, secret := failedAlertWebhook(t)
	reject.Store(false)
	sink, err := dispatch.NewDestination(dispatch.Config{ID: "restore-test", Tenant: "tenant", Project: "project",
		Endpoint: hook.URL, Secret: secret, IncludeAlerts: true, AlertGroup: "restores"})
	if err != nil {
		t.Fatal(err)
	}
	store := dispatch.NewStore(db)
	if err := store.Register(ctx, sink); err != nil {
		t.Fatal(err)
	}
	mail, rejectMail, messages := failedAlertSMTP(t)
	rejectMail.Store(false)
	mailSink, err := dispatch.NewDestination(dispatch.Config{ID: "restore-mail", Tenant: "tenant", Project: "project",
		SMTP: &mail, IncludeAlerts: true, AlertGroup: "restores"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Register(ctx, mailSink); err != nil {
		t.Fatal(err)
	}
	publisher, err := dispatch.NewPublisher(ctx, store, []dispatch.Destination{sink, mailSink}, hook.Client())
	if err != nil {
		t.Fatal(err)
	}
	publishing, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(publishing, dispatch.PublisherLive) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	check := func(count int, subject, source, reason string, events int) {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project'
 THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
		if worked, err := controller.EvaluateNext(ctx); err != nil || !worked {
			t.Fatalf("evaluation worked=%v err=%v", worked, err)
		}
		var page alerts.Page
		send("GET", "/v1/tenants/tenant/projects/project/alerts?rule="+rule+"&status=all", "viewer", "", 200, &page)
		if len(page.Items) != count {
			t.Fatalf("unexpected alerts: %+v", page.Items)
		}
		if count > 0 {
			a := page.Items[0]
			if a.SubjectID != subject || a.SourceStatus != source || a.ResolutionReason != reason || (reason == "") != (a.Status == "open") {
				t.Fatalf("unexpected alert: %+v", a)
			}
		}
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_operation_event_outbox WHERE sink_id='restore-test' AND convert_from(body,'UTF8')::jsonb->>'rule'=$1`, rule).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != events {
			t.Fatalf("outbox=%d want %d", n, events)
		}
	}
	await := func(total int, source, trigger string) {
		t.Helper()
		for _, eventType := range []string{"project.alert.opened", "project.alert.resolved"} {
			waitDeliveryRows(t, db, "delivered_at", eventType, total*2, "restore-test", "restore-mail")
			select {
			case event := <-events:
				if event.SourceStatus != source || event.EventType != eventType {
					t.Fatalf("恢复通知不符 %+v", event)
				}
			case <-time.After(time.Second):
				t.Fatal("没有收到签名恢复通知")
			}
			select {
			case msg := <-messages:
				if !strings.Contains(msg, "Trigger: "+trigger) || strings.Contains(msg, "billing") {
					t.Fatal("恢复邮件原因错误或泄露了目标名")
				}
			case <-time.After(time.Second):
				t.Fatal("没有收到恢复邮件")
			}
		}
	}
	const mysql = "site/site-mysql-pitr/billing"
	check(0, "", "", "", 0)
	settleLedgerPITR(t, send, "mysql", "mysql-missed", false)
	check(1, mysql, "missed", "", 1)
	settleLedgerPITR(t, send, "postgres", "pg-met", true)
	check(1, mysql, "missed", "", 1)
	settleLedgerPITR(t, send, "mysql", "mysql-met", true)
	// 数据库中的成功标记不能代替原回执，损坏的实测数据不能触发恢复通知。
	var original string
	if err := db.QueryRowContext(ctx, `SELECT receipt::text FROM cmp_local_operations WHERE operation_id='mysql-met'`).Scan(&original); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{
		`jsonb_set(receipt,'{mysql_pitr}','{}')`,
		`jsonb_set(receipt,'{mysql_pitr,operation_id}','"other"')`,
		`jsonb_set(receipt,'{mysql_pitr,observed_rto_ms}','1')`,
		`jsonb_set(receipt,'{mysql_pitr,observed_rpo_ms}','"invalid"')`,
		`jsonb_set(receipt,'{mysql_pitr,objectives_met}','false')`,
	} {
		diagnosticExec(t, db, `UPDATE cmp_local_operations SET receipt=`+bad+` WHERE operation_id='mysql-met'`)
		check(1, mysql, "missed", "", 1)
		var page recoveryLedgerTestPage
		send("GET", recoveryLedgerPath+"?kind=site-mysql-pitr&outcome=met", "viewer", "", 200, &page)
		if len(page.Items) != 0 {
			t.Fatal("invalid proof returned as met")
		}
		raw := send("GET", recoveryLedgerPath+"?kind=site-mysql-pitr&outcome=unmeasured", "viewer", "", 200, &page)
		if len(page.Items) != 1 || page.Items[0].ID != "mysql-met" || page.Items[0].Measurement != nil || !strings.Contains(raw, `"receipt_state":"unverified"`) {
			t.Fatalf("invalid proof missing from ledger: %+v", page.Items)
		}
		diagnosticExec(t, db, `UPDATE cmp_local_operations SET receipt=$1::jsonb WHERE operation_id='mysql-met'`, original)
	}

	// 已检查的失败记录被更新的达标记录取代，旧结果不能再次触发告警。
	check(1, mysql, "missed", "aligned", 2)
	diagnosticExec(t, db, migrations.LocalRecoveryAlerts(), "tenant", "project", `[{"connector_id":"site","operation_id":"mysql-missed","outcome":"missed"}]`)
	check(1, mysql, "missed", "aligned", 2)
	await(1, "missed", "Recovery exceeded")
	diagnosticExec(t, db, `INSERT INTO cmp_local_operations
 (tenant_id,project_id,connector_id,operation_id,plan,requester,status,dispatch_at)
 SELECT tenant_id,project_id,connector_id,id,plan,requester,state,stamp
 FROM cmp_local_operations CROSS JOIN (VALUES ('late','rejected',now()-interval '1 day'),
 ('cancel','cancelled',now()),('review','rejected',NULL),('waiting','requested',NULL)) v(id,state,stamp)
 WHERE operation_id='mysql-met'`)
	check(1, mysql, "missed", "aligned", 2)
	diagnosticExec(t, db, `INSERT INTO cmp_local_operations
 (tenant_id,project_id,connector_id,operation_id,plan,requester,status,dispatch_at)
 SELECT tenant_id,project_id,'second','no-proof',plan,requester,'rejected',now()
 FROM cmp_local_operations WHERE operation_id='mysql-met'`)
	const second = "second/site-mysql-pitr/billing"
	check(2, second, "unmeasured", "", 3)
	diagnosticExec(t, db, `UPDATE cmp_local_connectors SET revoked_at=now() WHERE connector_id='second'`)
	check(2, second, "unmeasured", "monitoring_ended", 4)
	await(2, "unmeasured", "Recovery ended")

	rule = overdue
	check(0, "", "", "", 0)
	diagnosticExec(t, db, `INSERT INTO cmp_local_operations
        (tenant_id,project_id,connector_id,operation_id,plan,requester,status)
        SELECT tenant_id,project_id,connector_id,'delay-'||i,
            jsonb_set(plan,'{manifest}',to_jsonb(((plan->>'manifest')::jsonb || '{"max_rto_ms":1}'::jsonb)::text)),
            requester,CASE WHEN i=1 THEN 'requested' ELSE 'uncertain' END
        FROM cmp_local_operations CROSS JOIN generate_series(1,2) i WHERE operation_id='mysql-met'`)
	check(1, mysql, "overdue", "", 1)
	check(1, mysql, "overdue", "", 1)
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET status='cancelled' WHERE operation_id='delay-1'`)
	check(1, mysql, "overdue", "", 1)
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET status='rejected' WHERE operation_id='delay-2'`)
	check(1, mysql, "overdue", "aligned", 2)
	// 模拟判定后、写入前收到终态回执。过时的候选项不应重开告警。
	var stale string
	if err := db.QueryRowContext(ctx, `SELECT jsonb_build_array(jsonb_build_object('connector_id',connector_id,'operation_id',operation_id,'sha',plan->>'sha256'))::text FROM cmp_local_operations WHERE operation_id='delay-2'`).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	diagnosticExec(t, db, migrations.LocalRecoveryOverdue(), "tenant", "project", stale)
	check(1, mysql, "overdue", "aligned", 2)
	await(3, "overdue", "Recovery read-back pending")
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET status='requested' WHERE operation_id='delay-1'`)
	check(2, mysql, "overdue", "", 3)
	diagnosticExec(t, db, `UPDATE cmp_local_connectors SET revoked_at=now() WHERE connector_id='site'`)
	check(2, mysql, "overdue", "monitoring_ended", 4)
	await(4, "overdue", "Recovery read-back pending")
}
