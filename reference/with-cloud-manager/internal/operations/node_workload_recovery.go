package operations

import "with-cloud-manager/internal/provider"

type NodeRecoveryWorkload struct {
	provider.WorkloadScaleTarget
	Replicas int `json:"replicas"`
}

type NodeRecoveryWorkloads []NodeRecoveryWorkload

func (w NodeRecoveryWorkloads) Valid() bool {
	if w == nil {
		return true
	}
	if len(w) == 0 || len(w) > 16 {
		return false
	}
	items := make([]provider.ClusterWorkload, 0, len(w))
	for _, item := range w {
		if !item.Valid() || item.Replicas < 1 || item.Replicas > provider.MaxWorkloadScaleReplicas {
			return false
		}
		items = append(items, provider.ClusterWorkload{UID: item.UID, Namespace: item.Namespace, Kind: item.Kind, Name: item.Name})
	}
	return provider.NormalizeClusterWorkloads(items) == nil
}

type NodeRecoveryObservation struct {
	NodeRecoveryWorkload
	Convergence provider.WorkloadConvergence `json:"convergence"`
}

func (w NodeRecoveryWorkloads) Match(observations []NodeRecoveryObservation) bool {
	if len(w) != len(observations) {
		return false
	}
	expected := make(map[NodeRecoveryWorkload]bool, len(w))
	for _, item := range w {
		expected[item] = true
	}
	for _, item := range observations {
		if !expected[item.NodeRecoveryWorkload] || !item.Convergence.Matches(item.Kind, item.Replicas) {
			return false
		}
		delete(expected, item.NodeRecoveryWorkload)
	}
	return true
}
