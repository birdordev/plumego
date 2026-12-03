package cloud

import (
	"context"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

func readNodeWorkloadRecovery(ctx context.Context, target operations.NodeSchedulingEvidenceTarget, profile string,
	workloads operations.NodeRecoveryWorkloads, beforeRead func(context.Context, bool) error,
) ([]operations.NodeRecoveryObservation, error) {
	_, reader, err := loadWorkloadReaderProfile(ctx, target.Binding, profile, target.Region, target.Cluster)
	if err != nil {
		return nil, err
	}
	client, err := kubernetes.NewClient(reader.Config)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	client.SetReadBudget(beforeRead)
	results := make([]operations.NodeRecoveryObservation, 0, len(workloads))
	for _, workload := range workloads {
		observation, err := client.ReadWorkloadConvergence(ctx, workload.WorkloadScaleTarget)
		if err != nil {
			return nil, err
		}
		results = append(results, operations.NodeRecoveryObservation{NodeRecoveryWorkload: workload, Convergence: observation})
	}
	return results, nil
}

func readNodeSchedulingAndRecovery(ctx context.Context, client *kubernetes.NodeSchedulingClient, target operations.NodeSchedulingEvidenceTarget,
	profile, operation string, workloads operations.NodeRecoveryWorkloads, beforeRead func(context.Context, bool) error,
) (provider.NodeSchedulingObservation, string, []operations.NodeRecoveryObservation, error) {
	change := target.Intent.NodeSchedulingChange
	node, version, err := client.ReadNodeSchedulingEvidence(ctx, change, operation)
	if err != nil || len(workloads) == 0 || version != target.Intent.KubernetesVersion || !node.Matches(change, operation) {
		return node, version, nil, err
	}
	results, err := readNodeWorkloadRecovery(ctx, target, profile, workloads, beforeRead)
	if err != nil {
		return node, version, nil, err
	}
	node, version, err = client.ReadNodeSchedulingEvidence(ctx, change, operation)
	return node, version, results, err
}
