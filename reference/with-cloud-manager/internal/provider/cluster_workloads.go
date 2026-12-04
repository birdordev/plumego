package provider

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

const MaxClusterWorkloads = 5000

type WorkloadRolloutState string

const (
	WorkloadRolloutDeadlineExceeded WorkloadRolloutState = "deadline_exceeded"
	WorkloadRolloutComplete         WorkloadRolloutState = "complete"
	WorkloadRolloutScaledToZero     WorkloadRolloutState = "scaled_to_zero"
)

type ClusterWorkload struct {
	UID          string               `json:"uid"`
	Namespace    string               `json:"namespace"`
	Kind         string               `json:"kind"`
	Name         string               `json:"name"`
	Desired      *int                 `json:"desired,omitempty"`
	Ready        *int                 `json:"ready,omitempty"`
	Active       *int                 `json:"active,omitempty"`
	Succeeded    *int                 `json:"succeeded,omitempty"`
	Failed       *int                 `json:"failed,omitempty"`
	Suspended    *bool                `json:"suspended,omitempty"`
	Generation   int64                `json:"generation,string,omitempty"`
	RolloutState WorkloadRolloutState `json:"rollout_state,omitempty"`
	Job          *ClusterJob          `json:"job,omitempty"`
	CronJob      *ClusterCronJob      `json:"cron_job,omitempty"`
}

var workloadLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var workloadNamePart = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
var workloadUID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func ValidWorkloadNamespace(name string) bool { return workloadLabel.MatchString(name) }
func ValidWorkloadUID(uid string) bool        { return workloadUID.MatchString(uid) }

func ValidWorkloadName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if !workloadNamePart.MatchString(label) {
			return false
		}
	}
	return true
}

func NormalizeClusterWorkloads(items []ClusterWorkload) error {
	invalid := &Failure{Kind: InvalidResponse}
	if items == nil || len(items) > MaxClusterWorkloads {
		return invalid
	}
	uids := make(map[string]struct{}, len(items))
	for _, item := range items {
		if !item.Valid() {
			return invalid
		}
		if _, found := uids[item.UID]; found {
			return invalid
		}
		uids[item.UID] = struct{}{}
	}
	slices.SortFunc(items, compareWorkloads)
	for i := 1; i < len(items); i++ {
		if compareWorkloads(items[i-1], items[i]) == 0 {
			return invalid
		}
	}
	attachCronJobRuns(items)
	return nil
}

func compareWorkloads(a, b ClusterWorkload) int {
	return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
}

func (w ClusterWorkload) Valid() bool {
	if !ValidWorkloadNamespace(w.Namespace) || !ValidWorkloadUID(w.UID) || !ValidWorkloadName(w.Name) {
		return false
	}
	if w.Job != nil && (w.Kind != "Job" || !w.Job.valid()) {
		return false
	}
	if w.CronJob != nil && (w.Kind != "CronJob" || !w.CronJob.valid()) {
		return false
	}
	if w.RolloutState != "" && (w.Kind != "Deployment" || w.Generation <= 0 || w.Desired == nil) {
		return false
	}
	switch w.RolloutState {
	case "":
	case WorkloadRolloutDeadlineExceeded, WorkloadRolloutComplete:
		if *w.Desired <= 0 {
			return false
		}
	case WorkloadRolloutScaledToZero:
		if *w.Desired != 0 {
			return false
		}
	default:
		return false
	}
	switch w.Kind {
	case "Deployment", "StatefulSet":
		if w.Generation < 0 {
			return false
		}
	case "DaemonSet", "Job", "CronJob":
		if w.Generation != 0 {
			return false
		}
	default:
		return false
	}
	for _, count := range [...]*int{w.Desired, w.Ready, w.Active, w.Succeeded, w.Failed} {
		if count != nil && (*count < 0 || *count > 1_000_000) {
			return false
		}
	}
	return true
}

// WorkloadVersion is a subscription checkpoint for a single namespace and resource kind.
type WorkloadVersion struct {
	Namespace   string `json:"namespace"`
	Kind        string `json:"kind"`
	Version     string `json:"version"`
	CronDetails bool   `json:"cron_details,omitempty"`
}

type WorkloadObservation struct {
	Items                  []ClusterWorkload
	Versions               []WorkloadVersion
	DisappearedJobFailures []JobFailureObservation
}
