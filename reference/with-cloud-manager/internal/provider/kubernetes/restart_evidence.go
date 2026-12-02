package kubernetes

import (
	"context"

	"with-cloud-manager/internal/provider"
)

func (c *WorkloadRestartClient) ReadWorkloadRestartEvidence(ctx context.Context, change provider.WorkloadRestartChange, id string) (provider.WorkloadRestartObservation, string, error) {
	version, err := c.reader.readGitVersion(ctx)
	if err != nil {
		return provider.WorkloadRestartObservation{}, "", err
	}
	observation, err := c.readRestartConvergence(ctx, change, id)
	if err != nil {
		return provider.WorkloadRestartObservation{}, "", err
	}
	confirmedVersion, err := c.reader.readGitVersion(ctx)
	if err != nil {
		return provider.WorkloadRestartObservation{}, "", err
	}
	if confirmedVersion != version {
		return provider.WorkloadRestartObservation{}, "", &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return observation, version, nil
}

func (c *Client) readGitVersion(ctx context.Context) (string, error) {
	var response struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := c.get(ctx, "/version", nil, 16<<10, nil, &response); err != nil {
		return "", err
	}
	if !provider.ValidKubernetesGitVersion(response.GitVersion) {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return response.GitVersion, nil
}
