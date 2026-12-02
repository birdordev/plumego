package cloudtest

import (
	"net/http"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
)

func TestAcceptanceCacheProtectionAlerts(t *testing.T) {
	db, api := prepareFreshnessReport(t)
	seedCacheProtection(t, db)
	execFreshness(t, db, `INSERT INTO cmp_operation_event_sinks
		(sink_id,tenant_id,project_id,endpoint_hash,include_alerts)
		VALUES ('cache-coverage','lab','compute',decode(repeat('33',32),'hex'),true)`)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	due := func(project string) {
		t.Helper()
		execFreshness(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp() +
			CASE WHEN (tenant_id,project_id)=('lab',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
	}
	evaluate := func(project string) {
		t.Helper()
		due(project)
		if worked, err := store.EvaluateNext(t.Context()); err != nil || !worked {
			t.Fatalf("cache alert evaluation: worked=%t error=%v", worked, err)
		}
	}
	list := func(project, status string) map[string]alerts.Alert {
		t.Helper()
		path := "/v1/tenants/lab/projects/" + project + "/alerts?rule=cache_backup_coverage&status=" + status
		response := freshnessRequest(t, api, path, freshnessToken)
		requireFreshnessStatus(t, response, http.StatusOK)
		var page alerts.Page
		testsupport.DecodeProjectData(t, response, &page)
		items := make(map[string]alerts.Alert, len(page.Items))
		for _, item := range page.Items {
			if _, duplicate := items[item.AssetID]; duplicate || item.ResourceKind != "cache-instance" ||
				item.AssetID == "" || item.SubjectID != item.Account+"/"+item.Region+"/"+item.AssetID {
				t.Fatalf("bad cache alert identity: %+v", item)
			}
			items[item.AssetID] = item
		}
		return items
	}

	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT cache_notice_failure
		CHECK (convert_from(body,'UTF8')::jsonb->>'rule'<>'cache_backup_coverage') NOT VALID`)
	due("compute")
	if _, err := store.EvaluateNext(t.Context()); err == nil {
		t.Fatal("cache alert notification failure did not abort evaluation")
	}
	if got := list("compute", "all"); len(got) != 0 {
		t.Fatalf("alert leaked out of the failed transaction: %+v", got)
	}
	execFreshness(t, db, "ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT cache_notice_failure")
	due("compute")
	runConcurrentProjectEvaluators(t, store)
	opened := list("compute", "active")
	if len(opened) != 3 || opened["tc-node"].SourceStatus != "missing" || opened["ali-old"].SourceStatus != "outdated" ||
		opened["hw-stopped"].SourceStatus != "missing" {
		t.Fatalf("unexpected open cache alerts: %+v", opened)
	}
	evaluate("shared")
	if got := list("shared", "all"); len(got) != 0 {
		t.Fatalf("shared assets replicated owner alerts: %+v", got)
	}

	execFreshness(t, db, `
		UPDATE cmp_cache_backups SET observed_at=now()-interval '2 days' WHERE external_id='tc-node';
		UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE (tenant_id,account_id)=('lab','ali');
		UPDATE cmp_inventory_scopes SET credential_revision=credential_revision+1 WHERE (tenant_id,account_id,kind)=('lab','ali','cache-instance');
		UPDATE cmp_inventory_schedules SET enabled=false WHERE (tenant_id,account_id,target_id)=('lab','hw','hw-stopped')`)
	evaluate("compute")
	active := list("compute", "active")
	resolved := list("compute", "resolved")
	if len(active) != 2 || active["tc-node"].ID != opened["tc-node"].ID || active["ali-old"].ID != opened["ali-old"].ID ||
		len(resolved) != 1 || resolved["hw-stopped"].ResolutionReason != "monitoring_ended" {
		t.Fatalf("stale or rotated evidence closed an alert, or disabled monitoring stayed open: active=%+v resolved=%+v", active, resolved)
	}

	execFreshness(t, db, `
		UPDATE cmp_cache_backups SET observed_at=now()-interval '1 minute',backups=jsonb_build_array(
			jsonb_build_object('status','ready','scope','instance','started_at',now()-interval '1 hour'))
		WHERE external_id='tc-node' AND scope_id IN (SELECT scope_id FROM cmp_inventory_scopes WHERE tenant_id='lab');
		UPDATE cmp_inventory_schedules SET last_outcome='throttled',last_finished_at=now(),
			last_verified_failure_at=now(),last_verified_failure_revision=1
		WHERE (tenant_id,account_id,target_id)=('lab','tc','tc-node')`)
	evaluate("compute")
	if got := list("compute", "active"); len(got) != 2 || got["tc-node"].ID == "" {
		t.Fatalf("failed refresh masked a previously open alert: %+v", got)
	}
	execFreshness(t, db, `UPDATE cmp_cache_backups SET observed_at=clock_timestamp()
		WHERE external_id='tc-node' AND scope_id IN (SELECT scope_id FROM cmp_inventory_scopes WHERE tenant_id='lab')`)
	evaluate("compute")
	resolved = list("compute", "resolved")
	if len(resolved) != 2 || resolved["tc-node"].ID != opened["tc-node"].ID ||
		resolved["tc-node"].ResolutionReason != "aligned" {
		t.Fatalf("new ready evidence did not resolve the existing alert: %+v", resolved)
	}

	var openedEvents, recoveredEvents, endedEvents int
	err := db.QueryRowContext(t.Context(), `
		SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),
			count(*) FILTER (WHERE event_type='project.alert.resolved' AND body->>'resolution_reason'='aligned'),
			count(*) FILTER (WHERE event_type='project.alert.resolved' AND body->>'resolution_reason'='monitoring_ended')
		FROM (SELECT event_type,convert_from(body,'UTF8')::jsonb AS body FROM cmp_operation_event_outbox
			WHERE sink_id='cache-coverage') AS notice
		WHERE body->>'rule'='cache_backup_coverage'`).Scan(&openedEvents, &recoveredEvents, &endedEvents)
	if err != nil || openedEvents != 3 || recoveredEvents != 1 || endedEvents != 1 {
		t.Fatalf("unexpected cache notification counts: opened=%d recovered=%d ended=%d error=%v", openedEvents, recoveredEvents, endedEvents, err)
	}
}
