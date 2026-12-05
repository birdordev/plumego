package kubernetes

import (
	"context"

	"with-cloud-manager/internal/provider"
)

func (c *CronJobSuspensionClient) ReadCronJobSuspensionEvidence(ctx context.Context, change provider.CronJobSuspensionChange,
	operation, version string,
) (provider.CronJobSuspensionObservation, error) {
	var observation provider.CronJobSuspensionObservation
	if !change.Valid() || !provider.ValidWorkloadUID(operation) || !provider.ValidKubernetesGitVersion(version) {
		return observation, &provider.Failure{Kind: provider.Unauthorized}
	}
	if _, err := c.reader.matchWorkloadGitVersion(ctx, version); err != nil {
		return observation, err
	}
	job, err := c.readSuspensionCronJob(ctx, change)
	if err != nil {
		return observation, err
	}
	if !job.matchesSuspension(change, operation) {
		return observation, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if _, err := c.reader.matchWorkloadGitVersion(ctx, version); err != nil {
		return observation, err
	}
	return provider.CronJobSuspensionObservation{
		UID: job.Metadata.UID, Generation: job.Metadata.Generation, Suspended: job.Spec.Suspend, Marker: operation,
	}, nil
}
