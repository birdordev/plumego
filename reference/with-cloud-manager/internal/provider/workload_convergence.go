package provider

type WorkloadConvergence struct {
	Generation         int64                           `json:"generation"`
	ObservedGeneration int64                           `json:"observed_generation"`
	Desired            *int                            `json:"desired_replicas"`
	Pods               *int                            `json:"pods"`
	Ready              *int                            `json:"ready_pods"`
	Terminating        *int                            `json:"terminating_pods"`
	ControllerReplicas *int                            `json:"controller_replicas"`
	UpdatedReplicas    *int                            `json:"updated_replicas"`
	AvailableReplicas  *int                            `json:"available_replicas"`
	StatefulRevision   *StatefulSetRevisionConvergence `json:"stateful_revision,omitempty"`
}

type StatefulSetRevisionConvergence struct {
	RevisionsMatch *bool `json:"revisions_match"`
	UpdatedPods    *int  `json:"updated_pods"`
}

func (c WorkloadConvergence) Matches(kind string, replicas int) bool {
	return replicas >= 0 && replicas <= MaxWorkloadScaleReplicas && c.Generation > 0 && c.ObservedGeneration == c.Generation &&
		matchesWorkloadCount(c.Desired, replicas) && matchesWorkloadCount(c.Pods, replicas) &&
		matchesWorkloadCount(c.Ready, replicas) && matchesWorkloadCount(c.Terminating, 0) &&
		matchesWorkloadCount(c.ControllerReplicas, replicas) && matchesWorkloadCount(c.UpdatedReplicas, replicas) &&
		matchesWorkloadCount(c.AvailableReplicas, replicas) && c.matchesRevision(kind, replicas)
}

func (c WorkloadConvergence) matchesRevision(kind string, replicas int) bool {
	switch kind {
	case "Deployment":
		return c.StatefulRevision == nil
	case "StatefulSet":
		revision := c.StatefulRevision
		return revision != nil && matchesWorkloadCount(revision.UpdatedPods, replicas) &&
			revision.RevisionsMatch != nil && (replicas == 0 || *revision.RevisionsMatch)
	default:
		return false
	}
}

func matchesWorkloadCount(value *int, expected int) bool {
	return value != nil && *value == expected
}
