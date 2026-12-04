package provider

import (
	"testing"
	"time"
)

func TestCronJobLatestRunRequiresMatchingScheduleAndOwner(t *testing.T) {
	when := time.Date(2026, 12, 4, 10, 30, 0, 0, time.UTC)
	old := when.Add(-time.Minute)
	cron := ClusterWorkload{UID: "cron-uid", Namespace: "dev", Kind: "CronJob", Name: "backup",
		CronJob: &ClusterCronJob{Schedule: "* * * * *", LastScheduledAt: &when}}
	job := func(uid, ns, ownerUID string, at *time.Time, failed bool) ClusterWorkload {
		details := &ClusterJob{CronJob: &CronJobOwner{UID: ownerUID, Name: "backup"}, ScheduledAt: at, State: JobComplete}
		if failed {
			details.State = JobFailed
			details.FailureCode = JobDeadline
		}
		return ClusterWorkload{UID: uid, Namespace: ns, Kind: "Job", Name: uid, Job: details}
	}
	exact := job("matched", "dev", "cron-uid", &when, true)
	for _, tc := range []struct {
		name string
		jobs []ClusterWorkload
		want CronJobLatestRun
	}{
		{"同一调度和控制器", []ClusterWorkload{exact, job("other-time", "dev", "cron-uid", &old, false)},
			CronJobLatestRun{State: CronJobRunFailed, JobUID: "matched"}},
		{"跨命名空间、旧 UID 和手动任务", []ClusterWorkload{
			job("other-namespace", "other", "cron-uid", &when, false), job("old-uid", "dev", "previous-cron", &when, false),
			job("manual", "dev", "cron-uid", nil, false),
		}, CronJobLatestRun{State: CronJobRunUnobserved}},
		{"同一时间多个 Job", []ClusterWorkload{exact, job("duplicate", "dev", "cron-uid", &when, false)},
			CronJobLatestRun{State: CronJobRunAmbiguous}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := append([]ClusterWorkload{cron}, tc.jobs...)
			if err := NormalizeClusterWorkloads(items); err != nil {
				t.Fatal(err)
			}
			for _, item := range items {
				if item.CronJob != nil && (item.CronJob.LatestRun == nil || *item.CronJob.LatestRun != tc.want) {
					t.Fatalf("最近一次调度关联不符，得到 %+v，预期 %+v", item.CronJob.LatestRun, tc.want)
				}
			}
		})
	}
	if cron.CronJob.LatestRun != nil {
		t.Fatal("归一化修改了上一轮的快照")
	}
	items := []ClusterWorkload{cron, exact}
	if err := NormalizeClusterWorkloads(items); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeClusterWorkloads(items[:1]); err != nil {
		t.Fatal(err)
	}
	if items[0].CronJob.LatestRun.State != CronJobRunUnobserved {
		t.Fatal("已移除 Job 仍出现在重新计算的关联中")
	}
}
