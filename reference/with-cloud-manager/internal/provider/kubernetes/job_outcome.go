package kubernetes

import (
	"time"

	"with-cloud-manager/internal/provider"
)

type workloadCondition struct {
	Type           string `json:"type"`
	Status         string `json:"status"`
	Reason         string `json:"reason"`
	LastTransition string `json:"lastTransitionTime"`
}

type workloadOwner struct {
	Version    string `json:"apiVersion"`
	Kind       string `json:"kind"`
	UID        string `json:"uid"`
	Name       string `json:"name"`
	Controller bool   `json:"controller"`
}

func (w workloadObject) clusterJob() *provider.ClusterJob {
	job := provider.ClusterJob{CronJob: controllingCronJob(w.Metadata.Owners)}
	if condition := terminalJobCondition(w.StatusFields.Conditions); condition != nil {
		job.State = provider.JobComplete
		if condition.Type == "Failed" {
			job.State, job.FailureCode = provider.JobFailed, jobFailureCode(condition.Reason)
		}
		if at, err := time.Parse(time.RFC3339, condition.LastTransition); err == nil && provider.ValidJobTransitionTime(at.UTC()) {
			utc := at.UTC()
			job.FinishedAt = &utc
		}
	}
	if job.State == "" && job.CronJob == nil {
		return nil
	}
	return &job
}

func terminalJobCondition(conditions []workloadCondition) *workloadCondition {
	var terminal *workloadCondition
	var completeSeen, failedSeen bool
	for index := range conditions {
		condition := &conditions[index]
		switch condition.Type {
		case "Complete":
			if completeSeen {
				return nil
			}
			completeSeen = true
		case "Failed":
			if failedSeen {
				return nil
			}
			failedSeen = true
		default:
			continue
		}
		if condition.Status == "True" {
			if terminal != nil {
				return nil
			}
			terminal = condition
		}
	}
	return terminal
}

func controllingCronJob(owners []workloadOwner) *provider.CronJobOwner {
	var controller *workloadOwner
	for index := range owners {
		owner := &owners[index]
		if owner.Controller {
			if controller != nil {
				return nil
			}
			controller = owner
		}
	}
	if controller == nil || controller.Version != "batch/v1" || controller.Kind != "CronJob" ||
		!provider.ValidWorkloadUID(controller.UID) || !provider.ValidWorkloadName(controller.Name) {
		return nil
	}
	return &provider.CronJobOwner{UID: controller.UID, Name: controller.Name}
}

func jobFailureCode(reason string) provider.JobFailureCode {
	switch reason {
	case "BackoffLimitExceeded":
		return provider.JobBackoffLimit
	case "DeadlineExceeded":
		return provider.JobDeadline
	case "PodFailurePolicy":
		return provider.JobPodPolicy
	default:
		return provider.JobOtherFailure
	}
}
