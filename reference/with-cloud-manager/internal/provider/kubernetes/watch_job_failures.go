package kubernetes

import (
	"cmp"
	"slices"

	"with-cloud-manager/internal/provider"
)

func rememberJobFailure(failures map[string]provider.JobFailureObservation, item provider.ClusterWorkload) {
	if failures == nil || item.Job == nil || item.Job.State != provider.JobFailed || item.Job.FinishedAt == nil {
		return
	}
	if _, exists := failures[item.UID]; !exists {
		failures[item.UID] = provider.JobFailureObservation{
			UID: item.UID, FinishedAt: *item.Job.FinishedAt, Code: item.Job.FailureCode,
		}
	}
}

func disappearedJobFailures(previous provider.WorkloadObservation, current []provider.ClusterWorkload, snapshots []collectionSnapshot) []provider.JobFailureObservation {
	failures := make(map[string]provider.JobFailureObservation)
	if len(previous.Versions) != 0 {
		for _, item := range previous.Items {
			rememberJobFailure(failures, item)
		}
	}
	for _, snapshot := range snapshots {
		for uid, failure := range snapshot.jobFailures {
			if _, exists := failures[uid]; !exists {
				failures[uid] = failure
			}
		}
	}
	if len(failures) == 0 {
		return nil
	}
	for _, item := range current {
		delete(failures, item.UID)
	}
	var disappeared []provider.JobFailureObservation
	for _, failure := range failures {
		disappeared = append(disappeared, failure)
	}
	slices.SortFunc(disappeared, func(a, b provider.JobFailureObservation) int { return cmp.Compare(a.UID, b.UID) })
	return disappeared
}
