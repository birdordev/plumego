package provider

import (
	"strings"
	"time"
)

type CronJobRunState string

const (
	CronJobRunUnobserved CronJobRunState = "unobserved"
	CronJobRunObserved   CronJobRunState = "observed"
	CronJobRunComplete   CronJobRunState = "complete"
	CronJobRunFailed     CronJobRunState = "failed"
	CronJobRunAmbiguous  CronJobRunState = "ambiguous"
)

type ClusterCronJob struct {
	Schedule                string            `json:"schedule"`
	TimeZone                string            `json:"time_zone,omitempty"`
	ConcurrencyPolicy       string            `json:"concurrency_policy,omitempty"`
	StartingDeadlineSeconds *int64            `json:"starting_deadline_seconds,string,omitempty"`
	LastScheduledAt         *time.Time        `json:"last_scheduled_at,omitempty"`
	LastSuccessfulAt        *time.Time        `json:"last_successful_at,omitempty"`
	LatestRun               *CronJobLatestRun `json:"latest_run,omitempty"`
}

type CronJobLatestRun struct {
	State  CronJobRunState `json:"state"`
	JobUID string          `json:"job_uid,omitempty"`
}

func ValidCronJobSchedule(schedule string) bool {
	return len(schedule) <= 256 && strings.TrimSpace(schedule) != "" &&
		!strings.ContainsFunc(schedule, func(r rune) bool { return r < ' ' || r > '~' })
}

func ValidCronJobTimeZone(zone string) bool {
	if len(zone) > 128 {
		return false
	}
	return !strings.ContainsFunc(zone, func(r rune) bool {
		alphanumeric := r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		return !alphanumeric && !strings.ContainsRune("_/+-", r)
	})
}

func (c ClusterCronJob) valid() bool {
	if !ValidCronJobSchedule(c.Schedule) || !ValidCronJobTimeZone(c.TimeZone) ||
		(c.StartingDeadlineSeconds != nil && *c.StartingDeadlineSeconds < 0) ||
		(c.LastScheduledAt != nil && !ValidJobTransitionTime(*c.LastScheduledAt)) ||
		(c.LastSuccessfulAt != nil && !ValidJobTransitionTime(*c.LastSuccessfulAt)) {
		return false
	}
	switch c.ConcurrencyPolicy {
	case "", "Allow", "Forbid", "Replace":
	default:
		return false
	}
	if c.LatestRun == nil {
		return true
	}
	if c.LastScheduledAt == nil {
		return false
	}
	switch c.LatestRun.State {
	case CronJobRunUnobserved, CronJobRunAmbiguous:
		return c.LatestRun.JobUID == ""
	case CronJobRunObserved, CronJobRunComplete, CronJobRunFailed:
		return ValidWorkloadUID(c.LatestRun.JobUID)
	default:
		return false
	}
}

func attachCronJobRuns(items []ClusterWorkload) {
	cronJobs := make(map[string]*ClusterWorkload)
	for index := range items {
		item := &items[index]
		if item.CronJob == nil {
			continue
		}
		// 检查点可能复用此前的指针。本轮关联使用副本并重新计算。
		projection := *item.CronJob
		projection.LatestRun = nil
		item.CronJob = &projection
		if projection.LastScheduledAt != nil {
			projection.LatestRun = &CronJobLatestRun{State: CronJobRunUnobserved}
			cronJobs[item.UID] = item
		}
	}
	if len(cronJobs) == 0 {
		return
	}
	for _, item := range items {
		if item.Job == nil || item.Job.CronJob == nil || item.Job.ScheduledAt == nil {
			continue
		}
		parent := cronJobs[item.Job.CronJob.UID]
		if parent == nil || parent.Namespace != item.Namespace || parent.Name != item.Job.CronJob.Name ||
			!item.Job.ScheduledAt.Equal(*parent.CronJob.LastScheduledAt) {
			continue
		}
		run := parent.CronJob.LatestRun
		if run.State != CronJobRunUnobserved {
			*run = CronJobLatestRun{State: CronJobRunAmbiguous}
			continue
		}
		run.JobUID = item.UID
		switch item.Job.State {
		case JobComplete:
			run.State = CronJobRunComplete
		case JobFailed:
			run.State = CronJobRunFailed
		default:
			run.State = CronJobRunObserved
		}
	}
}
