package provider

import "time"

type JobState string
type JobFailureCode string

const (
	JobComplete JobState = "complete"
	JobFailed   JobState = "failed"

	JobBackoffLimit JobFailureCode = "backoff_limit_exceeded"
	JobDeadline     JobFailureCode = "deadline_exceeded"
	JobPodPolicy    JobFailureCode = "pod_failure_policy"
	JobOtherFailure JobFailureCode = "failed"
)

type ClusterJob struct {
	State       JobState       `json:"state,omitempty"`
	FinishedAt  *time.Time     `json:"finished_at,omitempty"`
	FailureCode JobFailureCode `json:"failure_code,omitempty"`
	CronJob     *CronJobOwner  `json:"cron_job,omitempty"`
	ScheduledAt *time.Time     `json:"scheduled_at,omitempty"`
}

type CronJobOwner struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

// JobFailureObservation 只保留构建失败告警所需的字段。
type JobFailureObservation struct {
	UID        string         `json:"job_uid"`
	FinishedAt time.Time      `json:"finished_at"`
	Code       JobFailureCode `json:"failure_code"`
}

func (j JobFailureObservation) Valid() bool {
	return ValidWorkloadUID(j.UID) && ValidJobTransitionTime(j.FinishedAt) && j.Code.valid()
}

func (j ClusterJob) valid() bool {
	if j.CronJob != nil && (!ValidWorkloadUID(j.CronJob.UID) || !ValidWorkloadName(j.CronJob.Name)) {
		return false
	}
	if j.FinishedAt != nil && !ValidJobTransitionTime(*j.FinishedAt) {
		return false
	}
	if j.ScheduledAt != nil && (j.CronJob == nil || !ValidJobTransitionTime(*j.ScheduledAt)) {
		return false
	}
	switch j.State {
	case "":
		return j.CronJob != nil && j.FinishedAt == nil && j.FailureCode == ""
	case JobComplete:
		return j.FailureCode == ""
	case JobFailed:
		return j.FailureCode.valid()
	}
	return false
}

func (c JobFailureCode) valid() bool {
	switch c {
	case JobBackoffLimit, JobDeadline, JobPodPolicy, JobOtherFailure:
		return true
	default:
		return false
	}
}

func ValidJobTransitionTime(t time.Time) bool {
	return t.Year() >= 1970 && t.Year() <= 9999
}
