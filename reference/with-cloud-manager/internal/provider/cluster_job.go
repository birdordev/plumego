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
}

type CronJobOwner struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

func (j ClusterJob) valid() bool {
	if j.CronJob != nil && (!ValidWorkloadUID(j.CronJob.UID) || !ValidWorkloadName(j.CronJob.Name)) {
		return false
	}
	if j.FinishedAt != nil && !ValidJobTransitionTime(*j.FinishedAt) {
		return false
	}
	switch j.State {
	case "":
		return j.CronJob != nil && j.FinishedAt == nil && j.FailureCode == ""
	case JobComplete:
		return j.FailureCode == ""
	case JobFailed:
		switch j.FailureCode {
		case JobBackoffLimit, JobDeadline, JobPodPolicy, JobOtherFailure:
			return true
		}
	}
	return false
}

func ValidJobTransitionTime(t time.Time) bool {
	return t.Year() >= 1970 && t.Year() <= 9999
}
