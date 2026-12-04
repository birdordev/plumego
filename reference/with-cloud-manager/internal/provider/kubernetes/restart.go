package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"with-cloud-manager/internal/provider"
)

const restartAnnotation = "cloud-manager.plumego.io/restart-operation"
const mergePatchJSON = "application/merge-patch+json"

var errRestartPending = errors.New("workload restart is not yet observed")

type WorkloadRestartClient struct {
	reader, writer *Client
}

func NewWorkloadRestartClient(reader Config, writer *Config) (*WorkloadRestartClient, error) {
	readClient, err := NewClient(reader)
	if err != nil {
		return nil, err
	}
	client := &WorkloadRestartClient{reader: readClient}
	if writer != nil {
		client.writer, err = NewClient(*writer)
		if err != nil {
			return nil, err
		}
		if !readClient.config.IndependentBearerCredential(client.writer.config) {
			return nil, &provider.Failure{Kind: provider.Unauthorized}
		}
	}
	return client, nil
}

func (c *WorkloadRestartClient) CloseIdleConnections() {
	c.reader.CloseIdleConnections()
	if c.writer != nil {
		c.writer.CloseIdleConnections()
	}
}

type convergenceSpec struct {
	Replicas *int `json:"replicas"`
	Paused   bool `json:"paused"`
	Strategy struct {
		Type string `json:"type"`
	} `json:"strategy"`
	UpdateStrategy struct {
		Type          string `json:"type"`
		RollingUpdate struct {
			Partition int `json:"partition"`
		} `json:"rollingUpdate"`
	} `json:"updateStrategy"`
	Template struct {
		Metadata struct {
			Annotations struct {
				RestartOperation string `json:"cloud-manager.plumego.io/restart-operation"`
			} `json:"annotations"`
		} `json:"metadata"`
	} `json:"template"`
}

func (s convergenceSpec) restartAllowed(kind string) bool {
	if kind == "Deployment" {
		return !s.Paused && (s.Strategy.Type == "" || s.Strategy.Type == "RollingUpdate")
	}
	return (s.UpdateStrategy.Type == "" || s.UpdateStrategy.Type == "RollingUpdate") && s.UpdateStrategy.RollingUpdate.Partition == 0
}

func (c *WorkloadRestartClient) PrepareWorkloadRestart(ctx context.Context, change provider.WorkloadRestartChange, id string, dispatch provider.WorkloadDispatch) (func(context.Context) (string, error), error) {
	if c.writer == nil {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	if !change.Valid() || !provider.ValidWorkloadUID(id) || !slices.Contains(c.writer.config.Namespaces, change.Namespace) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := c.writer.checkIdentity(ctx); err != nil {
		return nil, err
	}
	var version string
	proof, err := c.reader.readWorkloadConvergence(ctx, change.WorkloadScaleTarget, "", func(item convergenceWorkload) error {
		if item.Metadata.Generation != change.Generation || *item.Spec.Replicas != change.Replicas ||
			!item.Spec.restartAllowed(change.Kind) || item.Spec.Template.Metadata.Annotations.RestartOperation == id {
			return &provider.Failure{Kind: provider.PreconditionFailed}
		}
		version = item.Metadata.ResourceVersion
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !proof.Matches(change.Kind, change.Replicas) {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	body, err := json.Marshal(map[string]any{
		"metadata": map[string]string{"uid": change.UID, "resourceVersion": version},
		"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
			"annotations": map[string]string{restartAnnotation: id},
		}}},
	})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (string, error) {
		if err := c.reader.authorizeWorkloadDispatch(ctx, dispatch); err != nil {
			return "", err
		}
		return "", c.sendRestart(ctx, change, id, body)
	}, nil
}

func (c *WorkloadRestartClient) sendRestart(ctx context.Context, change provider.WorkloadRestartChange, id string, body []byte) error {
	resp, err := c.writer.sendKubernetesJSON(ctx, http.MethodPatch, workloadObjectPath(change.WorkloadScaleTarget), nil, body, mergePatchJSON, http.StatusOK)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var saved convergenceWorkload
	if decodeKubernetesJSON(resp.Body, maxPageBytes, &saved) != nil || validateConvergenceWorkload(saved, change.WorkloadScaleTarget) != nil ||
		checkRestartMarker(saved, change, id) != nil {
		return &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return nil
}

func (c *WorkloadRestartClient) ObserveWorkloadRestart(ctx context.Context, change provider.WorkloadRestartChange, id string) (provider.ActionResult, error) {
	proof, err := c.readRestartConvergence(ctx, change, id)
	if errors.Is(err, errRestartPending) {
		return provider.ActionPending, nil
	}
	if err != nil {
		return "", err
	}
	if proof.MatchesRestart(change, id) {
		return provider.ActionSucceeded, nil
	}
	return provider.ActionPending, nil
}

func (c *WorkloadRestartClient) readRestartConvergence(ctx context.Context, change provider.WorkloadRestartChange, id string) (provider.WorkloadRestartObservation, error) {
	var result provider.WorkloadRestartObservation
	if !change.Valid() || !provider.ValidWorkloadUID(id) {
		return result, &provider.Failure{Kind: provider.Unauthorized}
	}
	proof, err := c.reader.readWorkloadConvergence(ctx, change.WorkloadScaleTarget, "", func(item convergenceWorkload) error {
		result.Marker = item.Spec.Template.Metadata.Annotations.RestartOperation
		return checkRestartMarker(item, change, id)
	})
	if err != nil {
		return provider.WorkloadRestartObservation{}, err
	}
	result.WorkloadConvergence = proof
	return result, nil
}

func checkRestartMarker(item convergenceWorkload, change provider.WorkloadRestartChange, id string) error {
	marker := item.Spec.Template.Metadata.Annotations.RestartOperation
	if item.Metadata.Generation == change.Generation && marker != id {
		return errRestartPending
	}
	if item.Metadata.Generation != change.Generation+1 || marker != id ||
		*item.Spec.Replicas != change.Replicas || !item.Spec.restartAllowed(change.Kind) {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}
