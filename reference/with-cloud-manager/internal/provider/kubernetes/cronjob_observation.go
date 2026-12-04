package kubernetes

import (
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

type cronJobSpec struct {
	Schedule                string `json:"schedule"`
	TimeZone                string `json:"timeZone"`
	ConcurrencyPolicy       string `json:"concurrencyPolicy"`
	StartingDeadlineSeconds *int64 `json:"startingDeadlineSeconds"`
}

type cronJobStatus struct {
	LastScheduleTime   string `json:"lastScheduleTime"`
	LastSuccessfulTime string `json:"lastSuccessfulTime"`
}

func (w workloadObject) cronJobDetails() *provider.ClusterCronJob {
	spec, status := w.Spec.cronJobSpec, w.StatusFields.cronJobStatus
	schedule := strings.ReplaceAll(spec.Schedule, "\t", " ")
	if !provider.ValidCronJobSchedule(schedule) {
		return nil
	}
	item := &provider.ClusterCronJob{
		Schedule: schedule, LastScheduledAt: workloadTime(status.LastScheduleTime),
		LastSuccessfulAt: workloadTime(status.LastSuccessfulTime),
	}
	if provider.ValidCronJobTimeZone(spec.TimeZone) {
		item.TimeZone = spec.TimeZone
	}
	switch spec.ConcurrencyPolicy {
	case "Allow", "Forbid", "Replace":
		item.ConcurrencyPolicy = spec.ConcurrencyPolicy
	}
	if spec.StartingDeadlineSeconds != nil && *spec.StartingDeadlineSeconds >= 0 {
		item.StartingDeadlineSeconds = spec.StartingDeadlineSeconds
	}
	return item
}

func workloadTime(value string) *time.Time {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil
	}
	parsed = parsed.UTC()
	if !provider.ValidJobTransitionTime(parsed) {
		return nil
	}
	return &parsed
}

func (s workloadSource) wantsCronDetails() bool {
	return s.kind == "Job" || s.kind == "CronJob"
}
