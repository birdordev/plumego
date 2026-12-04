package cloudtest

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/provider"
)

const (
	liveJobFixtureEnv = "CLOUD_MANAGER_TEST_KUBERNETES_JOB_FIXTURE"
	liveJobHistory    = "acceptance-job-history"
	liveJobFailure    = "acceptance-job-failure"
	liveJobRetry      = "acceptance-job-retry"
)

func TestAcceptanceLiveKubernetesJobAlert(t *testing.T) {
	path := os.Getenv(liveJobFixtureEnv)
	if path == "" {
		t.Skip("未配置专用 Kubernetes Job 告警验收")
	}
	fixture := readLiveKubernetesFixture(t, path)
	reader := newLiveKubernetesReader(t, fixture.Reader)
	var version struct{ GitVersion string }
	if err := json.Unmarshal(reader.read(t, "/version", http.StatusOK), &version); err != nil || version.GitVersion != fixture.GitVersion {
		t.Fatalf("专用 Kubernetes 版本与夹具不符，版本 %q，错误 %v", version.GitVersion, err)
	}
	owner := readLiveBatchOwner(t, reader)
	history := createLiveBatchJob(t, reader, fixture.WriterToken, owner, liveJobHistory, "exit 1")
	waitLiveBatchJob(t, reader, liveJobHistory, "Failed")
	db, api, schedule, execute := prepareLiveKubernetesWatch(t, fixture.Reader)
	cluster := fixture.Reader.IdentityUID
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared');
		INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts) VALUES
		('job-owner','tenant','finance',decode(repeat('73',32),'hex'),true),
		('job-shared','tenant','shared',decode(repeat('74',32),'hex'),true)`)

	collect := func() map[string]provider.ClusterWorkload {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL
			WHERE schedule_id=$1::bigint`, schedule.ID)
		stop := startLiveKubernetesWatch(t, db, execute)
		defer stop()
		waitSiteScheduleOutcome(t, db, schedule.ID, "success")
		items := make(map[string]provider.ClusterWorkload)
		for _, workload := range readSiteWorkloads(t, api, siteWorkloadURL(cluster), http.StatusOK).Workloads {
			if workload.Kind == "Job" {
				items[workload.UID] = workload
			}
		}
		return items
	}
	evaluate := func(project string) {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+
			CASE WHEN (tenant_id,project_id)=('tenant',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
		evaluator := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
		if worked, err := evaluator.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("评估 Job 告警失败，worked=%t，错误 %v", worked, err)
		}
	}
	list := func(project, status string) []alerts.Alert {
		t.Helper()
		path := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1) + "/alerts?rule=" + alerts.KubernetesJobFailedRule + "&status=" + status
		response := scheduleResponse(t, api, http.MethodGet, path, summaryAdmin, "", "", http.StatusOK)
		var page alerts.Page
		testsupport.DecodeProjectData(t, response, &page)
		return page.Items
	}

	past := collect()[history]
	if past.Job == nil || past.Job.State != provider.JobFailed || past.Job.FinishedAt == nil {
		t.Fatal("未采集到已失败的历史 Job")
	}
	evaluate("finance")
	if len(list("finance", "all")) != 0 {
		t.Fatal("订阅启用前的失败 Job 触发了告警")
	}
	failedUID := createLiveBatchJob(t, reader, fixture.WriterToken, owner, liveJobFailure, "exit 1")
	waitLiveBatchJob(t, reader, liveJobFailure, "Failed")
	failed := collect()[failedUID]
	if failed.Job == nil || failed.Job.State != provider.JobFailed || failed.Job.FinishedAt == nil ||
		failed.Job.FailureCode != provider.JobBackoffLimit || failed.Job.CronJob == nil || *failed.Job.CronJob != owner {
		t.Fatalf("订阅未保存终态失败和 CronJob 归属，结果 %+v", failed.Job)
	}
	evaluate("finance")
	evaluate("finance")
	evaluate("shared")
	active := list("finance", "active")
	if len(active) != 1 || active[0].WorkloadUID != failedUID || active[0].AssetID != cluster ||
		active[0].SourceStatus != string(provider.JobBackoffLimit) || len(list("shared", "all")) != 0 {
		t.Fatalf("Job 告警去重、身份或项目隔离错误，结果 %+v", active)
	}
	checkLiveWorkloadAlertCLI(t, api, active[0])

	retryUID := createLiveBatchJob(t, reader, fixture.WriterToken, owner, liveJobRetry, "exit 0")
	waitLiveBatchJob(t, reader, liveJobRetry, "Complete")
	if got := collect()[retryUID]; got.Job == nil || got.Job.State != provider.JobComplete || got.UID == failedUID {
		t.Fatal("未采集到另一 UID 的成功 Job")
	}
	evaluate("finance")
	if stillOpen := list("finance", "active"); len(stillOpen) != 1 || stillOpen[0].ID != active[0].ID {
		t.Fatal("另一个 Job 成功后原执行告警未保留")
	}

	deleteLiveBatchFailure(t, reader, fixture.WriterToken, failedUID)
	pitrWait(t, "失败 Job 消失", func(context.Context) (bool, error) {
		req := newLiveBatchRequest(t, reader, reader.token, http.MethodGet, liveBatchPath("jobs", liveJobFailure), nil)
		res, err := reader.client.Do(req)
		if err != nil {
			return false, err
		}
		return res.StatusCode == http.StatusNotFound, res.Body.Close()
	})
	if _, exists := collect()[failedUID]; exists {
		t.Fatal("Job 清理后订阅快照仍包含原 UID")
	}
	evaluate("finance")
	resolved := list("finance", "resolved")
	if len(resolved) != 1 || resolved[0].ID != active[0].ID || resolved[0].ResolutionReason != "monitoring_ended" {
		t.Fatalf("Job 清理应结束原告警的监控，结果 %+v", resolved)
	}
	checkLiveBatchAlertOutbox(t, db, active[0])
	replayed, err := db.ExecContext(t.Context(), `INSERT INTO cmp_project_alerts
		(tenant_id,project_id,rule,subject_id,asset_id,resource_kind,account_id,region,source_status)
		SELECT tenant_id,project_id,rule,subject_id,asset_id,resource_kind,account_id,region,source_status
		FROM cmp_project_alerts WHERE alert_id=$1::uuid ON CONFLICT DO NOTHING`, active[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := replayed.RowsAffected(); err != nil || count != 0 {
		t.Fatalf("已结案的 Job UID 被重复写入告警，写入 %d 条，错误 %v", count, err)
	}
}

func checkLiveBatchAlertOutbox(t *testing.T, db *sql.DB, alert alerts.Alert) {
	t.Helper()
	var opened, closed, misplaced int
	err := db.QueryRowContext(t.Context(), `WITH events AS (
		SELECT sink_id,event_type,convert_from(body,'UTF8')::jsonb AS payload FROM cmp_operation_event_outbox)
		SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),
			count(*) FILTER (WHERE event_type='project.alert.resolved' AND payload->>'resolution_reason'='monitoring_ended'),
			count(*) FILTER (WHERE sink_id<>'job-owner' OR payload->>'alert_id' IS DISTINCT FROM $1
				OR payload->>'asset_id' IS DISTINCT FROM $2 OR payload->>'subject_id' IS DISTINCT FROM $3)
		FROM events WHERE payload->>'rule'=$4`, alert.ID, alert.AssetID, alert.SubjectID, alert.Rule).Scan(&opened, &closed, &misplaced)
	if err != nil || opened != 1 || closed != 1 || misplaced != 0 {
		t.Fatalf("Job 事务通知不符，触发 %d，结案 %d，归属错误 %d，错误 %v", opened, closed, misplaced, err)
	}
}
