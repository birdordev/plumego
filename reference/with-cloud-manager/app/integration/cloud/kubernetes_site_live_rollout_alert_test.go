package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/provider"
)

const rolloutAcceptanceName = "acceptance-rollout"

func TestAcceptanceLiveKubernetesRolloutAlert(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_KUBERNETES_ROLLOUT_ALERT") != "1" {
		t.Skip("未配置专用 Deployment 发布告警验收")
	}
	fixture := loadLiveKubernetesFixture(t)
	reader := newLiveKubernetesReader(t, fixture.Reader)
	cluster := fixture.Reader.IdentityUID
	var version struct{ GitVersion string }
	if err := json.Unmarshal(reader.read(t, "/version", http.StatusOK), &version); err != nil || version.GitVersion != fixture.GitVersion {
		t.Fatalf("专用 Kubernetes 版本与批准夹具不符，版本 %q，错误 %v", version.GitVersion, err)
	}
	db, api, schedule, execute := prepareLiveKubernetesWatch(t, fixture.Reader)
	const rule = alerts.KubernetesRolloutDeadlineRule
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared');
		INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts) VALUES
		('rollout-owner','tenant','finance',decode(repeat('71',32),'hex'),true),
		('rollout-shared','tenant','shared',decode(repeat('72',32),'hex'),true)`)

	collect := func() provider.ClusterWorkload {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL
			WHERE schedule_id=$1::bigint`, schedule.ID)
		stop := startLiveKubernetesWatch(t, db, execute)
		defer stop()
		waitSiteScheduleOutcome(t, db, schedule.ID, "success")
		for _, workload := range readSiteWorkloads(t, api, siteWorkloadURL(cluster), http.StatusOK).Workloads {
			if workload.Kind == "Deployment" && workload.Name == rolloutAcceptanceName {
				return workload
			}
		}
		t.Fatal("订阅快照没有专用 Deployment")
		return provider.ClusterWorkload{}
	}
	evaluate := func(project string) {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+
			CASE WHEN (tenant_id,project_id)=('tenant',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
		evaluator := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
		if worked, err := evaluator.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("评估 Deployment 告警失败，worked=%t，错误 %v", worked, err)
		}
	}
	list := func(project, status string) []alerts.Alert {
		t.Helper()
		path := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1) + "/alerts?rule=" + rule + "&status=" + status
		response := scheduleResponse(t, api, http.MethodGet, path, summaryAdmin, "", "", http.StatusOK)
		var page alerts.Page
		testsupport.DecodeProjectData(t, response, &page)
		return page.Items
	}

	initial := collect()
	if initial.RolloutState != provider.WorkloadRolloutComplete {
		t.Fatalf("初始 Deployment 发布未完成，状态 %q", initial.RolloutState)
	}
	evaluate("finance")
	if len(list("finance", "all")) != 0 {
		t.Fatal("健康发布触发了超时告警")
	}

	patchLiveRolloutPlacement(t, reader, fixture.WriterToken, initial.UID, map[string]string{"plumego.dev/acceptance": "unschedulable"})
	waitLiveRolloutCondition(t, reader, initial.UID, "ProgressDeadlineExceeded")
	failed := collect()
	if failed.UID != initial.UID || failed.Generation <= initial.Generation || failed.RolloutState != provider.WorkloadRolloutDeadlineExceeded {
		t.Fatalf("订阅快照缺少同一 Deployment 的当前发布故障，状态 %q", failed.RolloutState)
	}
	evaluate("finance")
	evaluate("finance")
	evaluate("shared")
	active := list("finance", "active")
	if len(active) != 1 || active[0].WorkloadUID != initial.UID || active[0].AssetID != cluster ||
		active[0].SourceStatus != "deadline_exceeded" || len(list("shared", "all")) != 0 {
		t.Fatalf("告警去重、对象归属或共享边界错误，报告 %+v", active)
	}
	checkLiveRolloutAlertCLI(t, api, active[0])

	patchLiveRolloutPlacement(t, reader, fixture.WriterToken, initial.UID, nil)
	waitLiveRolloutCondition(t, reader, initial.UID, "NewReplicaSetAvailable")
	recovered := collect()
	if recovered.UID != failed.UID || recovered.Generation <= failed.Generation || recovered.RolloutState != provider.WorkloadRolloutComplete {
		t.Fatalf("订阅快照缺少同一 Deployment 的确认恢复，状态 %q", recovered.RolloutState)
	}

	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET last_outcome='failure' WHERE schedule_id=$1::bigint`, schedule.ID)
	evaluate("finance")
	if held := list("finance", "active"); len(held) != 1 || held[0].ID != active[0].ID {
		t.Fatal("订阅最近一轮失败后使用了之前的快照结案")
	}
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET last_outcome='success' WHERE schedule_id=$1::bigint`, schedule.ID)
	evaluate("finance")
	resolved := list("finance", "resolved")
	if len(resolved) != 1 || resolved[0].ID != active[0].ID || resolved[0].ResolutionReason != "aligned" {
		t.Fatalf("确认恢复后未以 aligned 结束原告警，报告 %+v", resolved)
	}
	var opened, closed, misplaced int
	err := db.QueryRowContext(t.Context(), `WITH events AS (
		SELECT sink_id,event_type,convert_from(body,'UTF8')::jsonb AS payload FROM cmp_operation_event_outbox)
		SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),
			count(*) FILTER (WHERE event_type='project.alert.resolved' AND payload->>'resolution_reason'='aligned'),
			count(*) FILTER (WHERE sink_id<>'rollout-owner' OR payload->>'alert_id' IS DISTINCT FROM $1
				OR payload->>'asset_id' IS DISTINCT FROM $2 OR payload->>'subject_id' NOT LIKE '%/'||$3)
		FROM events WHERE payload->>'rule'=$4`, active[0].ID, cluster, initial.UID, rule).Scan(&opened, &closed, &misplaced)
	if err != nil || opened != 1 || closed != 1 || misplaced != 0 {
		t.Fatalf("事务通知不符，打开 %d，恢复 %d，归属错误 %d，错误 %v", opened, closed, misplaced, err)
	}
}

func checkLiveRolloutAlertCLI(t *testing.T, api http.Handler, item alerts.Alert) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	defer server.Close()
	var output bytes.Buffer
	err := commands.RunAlertsClient(t.Context(), []string{"list", "tenant", "finance", "--rule", item.Rule},
		server.URL, summaryAdmin, &output, server.Client().Transport)
	if err != nil || !bytes.Contains(output.Bytes(), []byte(item.WorkloadUID)) {
		t.Fatalf("CLI 未返回目标 Deployment 告警，错误 %v", err)
	}
}

func waitLiveRolloutCondition(t *testing.T, reader liveKubernetesReader, uid, reason string) {
	t.Helper()
	pitrWait(t, reason, func(context.Context) (bool, error) {
		var doc struct {
			Metadata struct {
				UID        string
				Generation int64
			}
			Status struct {
				ObservedGeneration int64
				Conditions         []struct {
					Type   string
					Reason string
				}
			}
		}
		if err := json.Unmarshal(reader.read(t, liveRolloutResource(), http.StatusOK), &doc); err != nil {
			return false, err
		}
		if doc.Metadata.UID != uid {
			t.Fatal("专用 Deployment 身份变化")
		}
		if doc.Metadata.Generation == doc.Status.ObservedGeneration {
			for _, condition := range doc.Status.Conditions {
				if condition.Type == "Progressing" && condition.Reason == reason {
					return true, nil
				}
			}
		}
		return false, nil
	})
}

func patchLiveRolloutPlacement(t *testing.T, reader liveKubernetesReader, token, uid string, selector map[string]string) {
	t.Helper()
	patch := []map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": uid},
		{"op": "test", "path": "/metadata/labels/app.kubernetes.io~1managed-by", "value": "plumego-acceptance"},
	}
	if selector != nil {
		patch = append(patch, map[string]any{"op": "add", "path": "/spec/template/spec/nodeSelector", "value": selector})
	} else {
		patch = append(patch, map[string]any{"op": "remove", "path": "/spec/template/spec/nodeSelector"})
	}
	body, err := json.Marshal(patch)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, reader.endpoint+liveRolloutResource(), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json-patch+json")
	response, err := reader.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("专用 Deployment 调度条件变更返回 %d", response.StatusCode)
	}
}

func liveRolloutResource() string {
	return "/apis/apps/v1/namespaces/" + liveKubernetesNamespace + "/deployments/" + rolloutAcceptanceName
}
