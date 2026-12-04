package cloudtest

import (
	"net/http"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/alerts"
)

func TestAcceptanceSiteInventoryAlertLifecycle(t *testing.T) {
	db, api := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts
		(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab','rack','compute','redfish','fixture-rack','private/rack','read_only'),
			('lab','edge','compute','kubernetes-site','fixture-edge','private/edge','read_only');
		INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id)
		VALUES ('lab','edge','shared');
		INSERT INTO cmp_inventory_schedules
			(tenant_id,account_id,region,kind,target_id,interval_seconds,scheduled_at,
			 failures,last_outcome,last_finished_at,last_verified_failure_at,last_verified_failure_revision)
		VALUES ('lab','rack','dc','bare-metal','',60,now()-interval '1 hour',3,'failure',now(),now(),1),
			('lab','edge','dev','kubernetes-workload-watch','anchor-1',60,now()-interval '1 hour',3,'throttled',now(),now(),1);
		INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts)
		VALUES ('site-alerts','lab','compute',decode(repeat('00',32),'hex'),true);
		UPDATE cmp_project_alert_checks SET next_at=now()+interval '1 hour';`)
	store := alerts.NewStore(db)
	evaluate := func(project string, wantError bool) {
		t.Helper()
		execFreshness(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()
			WHERE (tenant_id,project_id)=('lab',$1)`, project)
		worked, err := store.EvaluateNext(t.Context())
		if (err != nil) != wantError || worked == wantError {
			t.Fatalf("site alert evaluation: worked=%t, error=%v", worked, err)
		}
	}
	list := func(project, state string) []alerts.Alert {
		t.Helper()
		path := "/v1/tenants/lab/projects/" + project + "/alerts?status=" + state
		var page alerts.Page
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path, freshnessToken, "", "", http.StatusOK), &page)
		return page.Items
	}
	assert := func(state, account, reason string, want int) {
		t.Helper()
		count := 0
		for _, item := range list("compute", state) {
			if item.Account != account {
				continue
			}
			if item.ResolutionReason != reason {
				t.Fatalf("unexpected %s %s alarm: %+v", account, state, item)
			}
			count++
		}
		if count != want {
			t.Fatalf("%s alerts for %s: got %d, want %d", state, account, count, want)
		}
	}
	evaluate("compute", false)
	evaluate("shared", false)
	assert("active", "rack", "", 2)
	assert("active", "edge", "", 2)
	if len(list("shared", "all")) != 0 {
		t.Fatal("shared project received owning project site alerts")
	}

	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=2,
		mode=CASE WHEN account_id='rack' THEN 'suspended' ELSE 'pending' END
		WHERE tenant_id='lab' AND account_id IN ('rack','edge')`)
	evaluate("compute", false)
	assert("active", "edge", "", 2)
	assert("resolved", "rack", "monitoring_ended", 2)

	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET mode='read_only' WHERE (tenant_id,account_id)=('lab','edge');
		UPDATE cmp_inventory_schedules SET last_outcome='success',last_success_at=now(),
			last_verified_success_at=now(),last_verified_success_revision=1
		WHERE (tenant_id,account_id)=('lab','edge');`)
	evaluate("compute", false)
	assert("active", "edge", "", 2)

	execFreshness(t, db, `UPDATE cmp_inventory_schedules AS s SET last_verified_success_at=statement_timestamp(),
		last_verified_success_revision=a.credential_revision,last_finished_at=statement_timestamp()
		FROM cmp_cloud_accounts AS a
		WHERE (s.tenant_id,s.account_id)=(a.tenant_id,a.account_id) AND (a.tenant_id,a.account_id)=('lab','edge');
		ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_site_resolution
			CHECK (event_type<>'project.alert.resolved') NOT VALID;`)
	evaluate("compute", true)
	assert("active", "edge", "", 2)
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_site_resolution`)
	evaluate("compute", false)
	assert("resolved", "edge", "aligned", 2)
	assert("active", "edge", "", 0)
	var ended, aligned int
	err := db.QueryRowContext(t.Context(), `SELECT
		count(*) FILTER (WHERE payload->>'account'='rack' AND payload->>'resolution_reason'='monitoring_ended'),
		count(*) FILTER (WHERE payload->>'account'='edge' AND payload->>'resolution_reason'='aligned')
		FROM (SELECT convert_from(body,'UTF8')::jsonb AS payload FROM cmp_operation_event_outbox
			WHERE sink_id='site-alerts' AND event_type='project.alert.resolved') AS deliveries`).Scan(&ended, &aligned)
	if err != nil || ended != 2 || aligned != 2 {
		t.Fatalf("site resolution notifications: monitoring ended=%d. aligned=%d. Error: %v", ended, aligned, err)
	}

	execFreshness(t, db, `UPDATE cmp_inventory_schedules AS s SET
		last_verified_success_at=NULL,last_verified_success_revision=NULL,
		failures=3,last_outcome='failure',last_finished_at=statement_timestamp(),
		last_verified_failure_at=statement_timestamp(),last_verified_failure_revision=a.credential_revision
		FROM cmp_cloud_accounts AS a
		WHERE (s.tenant_id,s.account_id)=(a.tenant_id,a.account_id) AND (a.tenant_id,a.account_id)=('lab','edge');`)
	evaluate("compute", false)
	assert("active", "edge", "", 2)
	// 模拟评估器离线期间计划重新启用，新启用期在评估器恢复前再次达到告警门槛。
	execFreshness(t, db, `UPDATE cmp_project_alerts SET opened_at=statement_timestamp()-interval '45 minutes'
		WHERE (tenant_id,account_id)=('lab','edge') AND resolved_at IS NULL;
		UPDATE cmp_inventory_schedules SET scheduled_at=statement_timestamp()-interval '30 minutes'
		WHERE (tenant_id,account_id)=('lab','edge');`)
	evaluate("compute", false)
	assert("active", "edge", "", 0)
	var previousEpoch int
	err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_alerts
		WHERE (tenant_id,project_id,account_id)=('lab','compute','edge') AND resolution_reason='monitoring_ended'`).Scan(&previousEpoch)
	if err != nil || previousEpoch != 2 {
		t.Fatalf("previous monitoring interval was not closed: count=%d, error=%v", previousEpoch, err)
	}
	evaluate("compute", false)
	assert("active", "edge", "", 2)
}
