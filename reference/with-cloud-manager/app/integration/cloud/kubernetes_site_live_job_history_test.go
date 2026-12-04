package cloudtest

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceLiveKubernetesShortLivedJobAlert(t *testing.T) {
	path := os.Getenv(liveJobFixtureEnv)
	if path == "" {
		t.Skip("未配置短生命周期 Job 的隔离集群")
	}
	fixture := readLiveKubernetesFixture(t, path)
	reader := newLiveKubernetesReader(t, fixture.Reader)
	owner := readLiveBatchOwner(t, reader)
	db, api, plan, execute := prepareLiveKubernetesWatch(t, fixture.Reader)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared');
		INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts) VALUES
		('job-owner','tenant','finance',decode(repeat('73',32),'hex'),true),
		('job-shared','tenant','shared',decode(repeat('74',32),'hex'),true)`)
	collect := func() {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL
			WHERE schedule_id=$1::bigint`, plan.ID)
		stop := startLiveKubernetesWatch(t, db, execute)
		defer stop()
		waitSiteScheduleOutcome(t, db, plan.ID, "success")
	}
	countProof := func() int {
		t.Helper()
		var found int
		if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_kubernetes_job_failure_observations`).Scan(&found); err != nil {
			t.Fatal(err)
		}
		return found
	}
	due := func(project string) {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+
			CASE WHEN (tenant_id,project_id)=('tenant',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
	}
	evaluator := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func(project string) {
		t.Helper()
		due(project)
		if worked, err := evaluator.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("评估短生命周期 Job 告警失败，worked=%t，错误 %v", worked, err)
		}
	}
	list := func(project string) []alerts.Alert {
		t.Helper()
		path := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1) + "/alerts?rule=" + alerts.KubernetesJobFailedRule + "&status=all"
		var page alerts.Page
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path, summaryAdmin, "", "", http.StatusOK), &page)
		return page.Items
	}

	collect()
	uid := createLiveBatchJob(t, reader, fixture.WriterToken, owner, liveJobFailure, "exit 1")
	waitLiveBatchJob(t, reader, liveJobFailure, "Failed")
	deleteLiveBatchFailure(t, reader, fixture.WriterToken, uid)
	pitrWait(t, "Job 在订阅恢复前删除", func(context.Context) (bool, error) {
		req := newLiveBatchRequest(t, reader, reader.token, http.MethodGet, liveBatchPath("jobs", liveJobFailure), nil)
		res, err := reader.client.Do(req)
		if err != nil {
			return false, err
		}
		return res.StatusCode == http.StatusNotFound, res.Body.Close()
	})
	collect()
	for _, item := range readSiteWorkloads(t, api, siteWorkloadURL(fixture.Reader.IdentityUID), http.StatusOK).Workloads {
		if item.UID == uid {
			t.Fatal("源端已经移除的 Job 出现在当前资产快照")
		}
	}
	var code string
	err := db.QueryRowContext(t.Context(), `SELECT failure_code FROM cmp_kubernetes_job_failure_observations WHERE job_uid=$1`, uid).Scan(&code)
	if err != nil || code != string(provider.JobBackoffLimit) || countProof() != 1 {
		t.Fatalf("订阅恢复后未持久化短生命周期 Job 证据，原因 %q，错误 %v", code, err)
	}
	collect()
	evaluate("shared")
	if countProof() != 1 || len(list("shared")) != 0 {
		t.Fatal("共享项目读取或消费了失败证据")
	}

	execBillingSummary(t, db, `INSERT INTO cmp_kubernetes_job_failure_observations
		(scope_id,external_id,schedule_id,enabled_at,project_id,credential_revision,job_uid,finished_at,expires_at,failure_code)
		SELECT scope_id,external_id,schedule_id,enabled_at,project_id,credential_revision,job_uid||'-expired',
			finished_at-interval '30 days',expires_at-interval '30 days',failure_code
		FROM cmp_kubernetes_job_failure_observations WHERE job_uid=$1`, uid)
	if purged, err := controller.NewStore(db).PurgeExpiredInventoryEvents(t.Context()); err != nil || purged != 1 || countProof() != 1 {
		t.Fatalf("应仅清理过期证据，移除 %d 条，错误 %v", purged, err)
	}

	execBillingSummary(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_job_resolution
		CHECK (event_type<>'project.alert.resolved' OR convert_from(body,'UTF8')::jsonb->>'rule'<>'kubernetes_job_failed') NOT VALID`)
	due("finance")
	if worked, err := evaluator.EvaluateNext(t.Context()); worked || err == nil || len(list("finance")) != 0 || countProof() != 1 {
		t.Fatal("告警结案通知失败后，触发记录或失败证据未回滚")
	}
	execBillingSummary(t, db, `ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_job_resolution`)
	evaluate("finance")
	evaluate("finance")
	items := list("finance")
	if len(items) != 1 || items[0].WorkloadUID != uid || items[0].ResolutionReason != "monitoring_ended" ||
		items[0].Status != "resolved" || countProof() != 0 {
		t.Fatalf("短生命周期 Job 告警应触发并结案一次，结果 %+v", items)
	}
	checkLiveBatchAlertOutbox(t, db, items[0])
}
