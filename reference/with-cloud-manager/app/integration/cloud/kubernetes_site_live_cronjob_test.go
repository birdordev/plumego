package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const liveCronJobFixtureEnv = "CLOUD_MANAGER_TEST_KUBERNETES_CRONJOB_FIXTURE"
const liveNativeCronJob = "acceptance-native-cron"

func TestAcceptanceLiveKubernetesCronJobObservation(t *testing.T) {
	path := os.Getenv(liveCronJobFixtureEnv)
	if path == "" {
		t.Skip("未配置专用 CronJob 调度观测集群")
	}
	fixture := readLiveKubernetesFixture(t, path)
	reader := newLiveKubernetesReader(t, fixture.Reader)
	var version struct{ GitVersion string }
	if err := json.Unmarshal(reader.read(t, "/version", http.StatusOK), &version); err != nil || version.GitVersion != fixture.GitVersion {
		t.Fatalf("专用 Kubernetes 版本与夹具不符，版本 %q，错误 %v", version.GitVersion, err)
	}
	db, api, plan, execute := prepareLiveKubernetesWatch(t, fixture.Reader)
	cluster := fixture.Reader.IdentityUID
	target := siteWorkloadURL(cluster)

	collectRound := func() inventory.ClusterWorkloadsPage {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL
			WHERE schedule_id=$1::bigint`, plan.ID)
		stop := startLiveKubernetesWatch(t, db, execute)
		defer stop()
		waitSiteScheduleOutcome(t, db, plan.ID, "success")
		return readSiteWorkloads(t, api, target, http.StatusOK)
	}
	collect := func() inventory.ClusterWorkloadsPage {
		t.Helper()
		page := collectRound()
		for range 2 {
			cron, ok := findNativeCronJob(page.Workloads)
			if ok && cron.CronJob != nil && cron.CronJob.LatestRun != nil && cron.CronJob.LatestRun.State == provider.CronJobRunComplete {
				break
			}
			// 订阅窗口可能刚好赶上下一分钟启动的 Job。
			page = collectRound()
		}
		return page
	}
	verify := func(page inventory.ClusterWorkloadsPage) provider.ClusterWorkload {
		t.Helper()
		cron, ok := findNativeCronJob(page.Workloads)
		if !ok || cron.CronJob == nil {
			t.Fatal("快照缺少真实 CronJob 的调度信息")
		}
		details := cron.CronJob
		if details.Schedule != "* * * * *" || details.TimeZone != "Etc/UTC" || details.ConcurrencyPolicy != "Forbid" ||
			details.StartingDeadlineSeconds == nil || *details.StartingDeadlineSeconds != 40 || details.LastScheduledAt == nil ||
			details.LastSuccessfulAt == nil || details.LatestRun == nil || details.LatestRun.State != provider.CronJobRunComplete {
			t.Fatalf("CronJob 当前调度信息或最近执行不符，结果 %+v", details)
		}
		for _, item := range page.Workloads {
			if item.UID == details.LatestRun.JobUID && item.Kind == "Job" && item.Namespace == cron.Namespace &&
				item.Job != nil && item.Job.CronJob != nil && item.Job.CronJob.UID == cron.UID &&
				item.Job.ScheduledAt != nil && item.Job.ScheduledAt.Equal(*details.LastScheduledAt) {
				return cron
			}
		}
		t.Fatal("最近执行的 Job 缺少同一 CronJob UID 和调度注解")
		return provider.ClusterWorkload{}
	}

	first := verify(collect())
	// 保留游标，模拟尚未采集调度字段的旧检查点。
	execBillingSummary(t, db, `UPDATE cmp_cluster_workloads
		SET workloads=(SELECT jsonb_agg(CASE
		    WHEN item->>'kind'='CronJob' THEN item-'cron_job'
		    WHEN item->>'kind'='Job' AND item ? 'job' THEN jsonb_set(item,'{job}',(item->'job')-'scheduled_at')
		    ELSE item END ORDER BY pos) FROM jsonb_array_elements(workloads) WITH ORDINALITY AS entry(item,pos)),
		    watch_versions=(SELECT jsonb_agg(item-'cron_details' ORDER BY pos) FROM jsonb_array_elements(watch_versions) WITH ORDINALITY AS entry(item,pos))
		WHERE external_id=$1`, cluster)
	legacy, ok := findNativeCronJob(readSiteWorkloads(t, api, target, http.StatusOK).Workloads)
	if !ok || legacy.CronJob != nil {
		t.Fatal("未复现缺少调度字段的旧快照")
	}
	restored := verify(collect())
	var marked int
	err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_cluster_workloads AS saved
		CROSS JOIN LATERAL jsonb_array_elements(saved.watch_versions) AS version
		WHERE saved.external_id=$1 AND version->>'kind' IN ('CronJob','Job') AND version->>'cron_details'='true'`, cluster).Scan(&marked)
	if err != nil || marked != 2 || restored.UID != first.UID {
		t.Fatalf("CronJob 和 Job 未在订阅检查点完成回填，标记 %d，错误 %v", marked, err)
	}
	sharedTarget := strings.Replace(target, "/finance/", "/shared/", 1)
	readSiteWorkloads(t, api, sharedTarget, http.StatusNotFound)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	shared := verify(readSiteWorkloads(t, api, sharedTarget, http.StatusOK))
	if shared.CronJob.LatestRun.JobUID != restored.CronJob.LatestRun.JobUID {
		t.Fatal("归属项目和获准共享的项目读取到不同的最近 Job")
	}
	server := httptest.NewTLSServer(api)
	defer server.Close()
	var output bytes.Buffer
	err = commands.RunAssetsClient(t.Context(), []string{"cluster-workloads", "tenant", "finance", cluster,
		"--account", localKubeAccount, "--region", localKubeSite}, server.URL, summaryAdmin, &output, server.Client().Transport)
	if err != nil {
		t.Fatalf("CLI 未返回 CronJob 调度信息，错误 %v", err)
	}
	var cliPage inventory.ClusterWorkloadsPage
	if err := json.Unmarshal(output.Bytes(), &cliPage); err != nil {
		t.Fatalf("CLI 未返回有效工作负载 JSON，错误 %v", err)
	}
	cliCron := verify(cliPage)
	if cliCron.CronJob.LatestRun.JobUID != restored.CronJob.LatestRun.JobUID {
		t.Fatal("CLI 和项目 API 的最近 Job 不一致")
	}
	if strings.Contains(output.String(), fixture.Reader.Token) || strings.Contains(output.String(), fixture.WriterToken) {
		t.Fatal("集群访问令牌进入了 CLI 输出")
	}
}

func findNativeCronJob(items []provider.ClusterWorkload) (provider.ClusterWorkload, bool) {
	for _, item := range items {
		if item.Kind == "CronJob" && item.Name == liveNativeCronJob && item.Namespace == liveKubernetesNamespace {
			return item, true
		}
	}
	return provider.ClusterWorkload{}, false
}
