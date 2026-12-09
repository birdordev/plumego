package provider

import (
	"regexp"
	"time"
)

const MaxMonitoredPods = 10000

var podReason = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,95}$`)

type MonitoredPod struct {
	ReleaseOperation string               `json:"release_operation,omitempty"`
	UID              string               `json:"uid"`
	Name             string               `json:"name"`
	Node             string               `json:"node,omitempty"`
	Phase            string               `json:"phase"`
	Reason           string               `json:"reason,omitempty"`
	Ready            bool                 `json:"ready"`
	Deleting         bool                 `json:"deleting"`
	CreatedAt        time.Time            `json:"created_at"`
	Owner            *PodOwner            `json:"owner,omitempty"`
	Containers       []MonitoredContainer `json:"containers"`
}

type PodOwner struct {
	UID  string `json:"uid"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type MonitoredContainer struct {
	Name          string `json:"name"`
	Init          bool   `json:"init,omitempty"`
	Ready         bool   `json:"ready"`
	State         string `json:"state"`
	Reason        string `json:"reason,omitempty"`
	LastExit      string `json:"last_exit,omitempty"`
	RestartCount  int32  `json:"restarts"`
	CPURequest    *int64 `json:"cpu_request_milli,omitempty"`
	CPULimit      *int64 `json:"cpu_limit_milli,omitempty"`
	MemoryRequest *int64 `json:"memory_request_bytes,omitempty"`
	MemoryLimit   *int64 `json:"memory_limit_bytes,omitempty"`
}

func (p MonitoredPod) State() string {
	switch {
	case p.Deleting:
		return "terminating"
	case p.Phase == "Succeeded":
		return "completed"
	case p.Phase == "Failed":
		return "unhealthy"
	case p.Phase == "Unknown":
		return "unknown"
	}
	for _, item := range p.Containers {
		if item.Reason == "CrashLoopBackOff" || item.Reason == "ImagePullBackOff" || item.Reason == "ErrImagePull" ||
			item.Reason == "OOMKilled" || item.LastExit == "OOMKilled" && !item.Ready {
			return "unhealthy"
		}
	}
	if p.Phase == "Pending" {
		return "pending"
	}
	if p.Ready {
		return "ready"
	}
	return "unhealthy"
}

func (p MonitoredPod) Valid() bool {
	if !ValidWorkloadUID(p.UID) || !ValidWorkloadName(p.Name) || p.Node != "" && !ValidWorkloadName(p.Node) ||
		!validPodReason(p.Reason) || p.ReleaseOperation != "" && !ValidWorkloadUID(p.ReleaseOperation) || p.CreatedAt.IsZero() || len(p.Containers) == 0 || len(p.Containers) > 64 {
		return false
	}
	if p.Owner != nil && (!ValidWorkloadUID(p.Owner.UID) || !ValidWorkloadName(p.Owner.Name) || !podReason.MatchString(p.Owner.Kind)) {
		return false
	}
	switch p.Phase {
	case "Pending", "Running", "Succeeded", "Failed", "Unknown":
	default:
		return false
	}
	seen := make(map[string]bool, len(p.Containers))
	for _, c := range p.Containers {
		if !ValidWorkloadNamespace(c.Name) || seen[c.Name] || c.RestartCount < 0 ||
			!validPodReason(c.Reason) || !validPodReason(c.LastExit) {
			return false
		}
		seen[c.Name] = true
		switch c.State {
		case "waiting", "running", "terminated", "unknown":
		default:
			return false
		}
		for _, amount := range []*int64{c.CPURequest, c.CPULimit, c.MemoryRequest, c.MemoryLimit} {
			if amount != nil && (*amount < 0 || *amount >= 1<<53) {
				return false
			}
		}
	}
	return true
}

func validPodReason(value string) bool {
	return value == "" || podReason.MatchString(value)
}
