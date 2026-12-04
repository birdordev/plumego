package kubernetes

import "with-cloud-manager/internal/provider"

type deploymentRolloutStatus struct {
	ObservedGeneration int64 `json:"observedGeneration"`
	Replicas           int   `json:"replicas"`
	UpdatedReplicas    int   `json:"updatedReplicas"`
	AvailableReplicas  int   `json:"availableReplicas"`
	Conditions         []struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"conditions"`
}

func (w workloadObject) deploymentRolloutState() provider.WorkloadRolloutState {
	status := w.StatusFields.deploymentRolloutStatus
	if w.Spec.Paused || w.Spec.Replicas == nil || w.Metadata.Generation <= 0 || status.ObservedGeneration != w.Metadata.Generation {
		return ""
	}
	desired := *w.Spec.Replicas
	if desired == 0 && status.Replicas == 0 && status.UpdatedReplicas == 0 && status.AvailableReplicas == 0 {
		return provider.WorkloadRolloutScaledToZero
	}
	if desired <= 0 {
		return ""
	}
	var state provider.WorkloadRolloutState
	found := false
	for _, condition := range status.Conditions {
		if condition.Type != "Progressing" {
			continue
		}
		if found {
			return ""
		}
		found = true
		switch {
		case condition.Status == "False" && condition.Reason == "ProgressDeadlineExceeded":
			state = provider.WorkloadRolloutDeadlineExceeded
		case condition.Status == "True" && condition.Reason == "NewReplicaSetAvailable" &&
			status.Replicas == desired && status.UpdatedReplicas == desired && status.AvailableReplicas == desired:
			state = provider.WorkloadRolloutComplete
		}
	}
	return state
}
