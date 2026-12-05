package kubernetes

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"with-cloud-manager/internal/provider"
)

const cronJobSuspensionAnnotation = "cloud-manager.plumego.io/cronjob-suspension-operation"

type CronJobSuspensionWriter struct {
	Token          string
	TokenFile      string
	ServiceAccount *ServiceAccountBinding
	Namespaces     []string
}

type CronJobSuspensionClient struct {
	reader, writer *Client
}

var _ provider.CronJobSuspender = (*CronJobSuspensionClient)(nil)

func NewCronJobSuspensionClient(readConfig Config, writer *CronJobSuspensionWriter) (*CronJobSuspensionClient, error) {
	reader, err := NewClient(readConfig)
	if err != nil {
		return nil, err
	}
	client := &CronJobSuspensionClient{reader: reader}
	if writer == nil {
		return client, nil
	}
	writeConfig, err := reader.config.WithBearerCredential(writer.Token, writer.TokenFile, writer.ServiceAccount)
	if err != nil || !reader.config.IndependentBearerCredential(writeConfig) || !ValidNamespaceScope(writer.Namespaces) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	for _, namespace := range writer.Namespaces {
		if !slices.Contains(reader.config.Namespaces, namespace) {
			return nil, &provider.Failure{Kind: provider.Unauthorized}
		}
	}
	writeConfig.Namespaces = writer.Namespaces
	client.writer, err = NewClient(writeConfig)
	if err != nil {
		return nil, err
	}
	return client, nil
}

func (c *CronJobSuspensionClient) CloseIdleConnections() {
	c.reader.CloseIdleConnections()
	if c.writer != nil {
		c.writer.CloseIdleConnections()
	}
}

type suspensionCronJob struct {
	typeMeta
	Metadata struct {
		objectMeta
		Generation        int64      `json:"generation"`
		DeletionTimestamp *time.Time `json:"deletionTimestamp"`
		Annotations       struct {
			Operation string `json:"cloud-manager.plumego.io/cronjob-suspension-operation"`
		} `json:"annotations"`
	} `json:"metadata"`
	Spec *struct {
		Suspend *bool `json:"suspend"`
	} `json:"spec"`
}

func (c *CronJobSuspensionClient) PrepareCronJobSuspension(ctx context.Context, change provider.CronJobSuspensionChange,
	operation string, dispatch provider.WorkloadDispatch,
) (func(context.Context) (string, error), error) {
	if c.writer == nil {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	if !change.Valid() || !provider.ValidWorkloadUID(operation) || !slices.Contains(c.writer.config.Namespaces, change.Namespace) ||
		dispatch.BeforeWrite == nil || !provider.ValidKubernetesGitVersion(dispatch.KubernetesVersion) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if _, err := c.reader.matchWorkloadGitVersion(ctx, dispatch.KubernetesVersion); err != nil {
		return nil, err
	}
	job, err := c.readSuspensionCronJob(ctx, change)
	if err != nil {
		return nil, err
	}
	if !job.awaitingSuspension(change, operation) {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err := c.writer.checkIdentity(ctx); err != nil {
		return nil, err
	}
	version := job.Metadata.ResourceVersion
	body, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"uid": change.UID, "resourceVersion": version,
			"annotations": map[string]string{cronJobSuspensionAnnotation: operation}},
		"spec": map[string]bool{"suspend": change.Suspended},
	})
	if err != nil {
		return nil, err
	}
	var attempted atomic.Bool
	return func(ctx context.Context) (string, error) {
		if !attempted.CompareAndSwap(false, true) {
			return "", &provider.Failure{Kind: provider.PreconditionFailed}
		}
		if err := c.reader.authorizeWorkloadDispatch(ctx, dispatch); err != nil {
			return "", err
		}
		return "", c.patchCronJobSuspension(ctx, change, operation, version, body)
	}, nil
}

func (c *CronJobSuspensionClient) patchCronJobSuspension(ctx context.Context, change provider.CronJobSuspensionChange,
	operation, version string, body []byte,
) error {
	resp, err := c.writer.sendKubernetesJSON(ctx, http.MethodPatch, cronJobObjectPath(change), nil, body, mergePatchJSON, http.StatusOK)
	if err != nil {
		if provider.IsFailure(err, provider.PreconditionFailed) || provider.IsFailure(err, provider.Unauthorized) ||
			provider.IsFailure(err, provider.Throttled) {
			return err
		}
		return &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	defer func() { _ = resp.Body.Close() }()
	var saved suspensionCronJob
	if decodeKubernetesJSON(resp.Body, maxPageBytes, &saved) != nil || saved.validate(change) != nil ||
		saved.Metadata.ResourceVersion == version || !saved.matchesSuspension(change, operation) {
		return &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return nil
}

func (c *CronJobSuspensionClient) ObserveCronJobSuspension(ctx context.Context, change provider.CronJobSuspensionChange,
	operation string,
) (provider.ActionResult, error) {
	if !change.Valid() || !provider.ValidWorkloadUID(operation) {
		return "", &provider.Failure{Kind: provider.Unauthorized}
	}
	job, err := c.readSuspensionCronJob(ctx, change)
	if err != nil {
		return "", err
	}
	if job.matchesSuspension(change, operation) {
		return provider.ActionSucceeded, nil
	}
	if job.awaitingSuspension(change, operation) {
		return provider.ActionPending, nil
	}
	return "", &provider.Failure{Kind: provider.PreconditionFailed}
}

func (c *CronJobSuspensionClient) readSuspensionCronJob(ctx context.Context, change provider.CronJobSuspensionChange) (suspensionCronJob, error) {
	var job suspensionCronJob
	if !slices.Contains(c.reader.config.Namespaces, change.Namespace) {
		return job, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := c.reader.checkIdentity(ctx); err != nil {
		return job, err
	}
	if err := c.reader.get(ctx, cronJobObjectPath(change), nil, maxPageBytes, newObservationBudget(), &job); err != nil {
		return job, err
	}
	return job, job.validate(change)
}

func cronJobObjectPath(change provider.CronJobSuspensionChange) string {
	return "/apis/batch/v1/namespaces/" + change.Namespace + "/cronjobs/" + change.Name
}

func (j suspensionCronJob) validate(change provider.CronJobSuspensionChange) error {
	if j.Version != "batch/v1" || j.Kind != "CronJob" || j.Metadata.Namespace != change.Namespace || j.Metadata.Name != change.Name ||
		!validResourceVersion(j.Metadata.ResourceVersion) || j.Metadata.Generation <= 0 || j.Spec == nil {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	if j.Metadata.UID != change.UID || j.Metadata.DeletionTimestamp != nil {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}

func (j suspensionCronJob) awaitingSuspension(change provider.CronJobSuspensionChange, operation string) bool {
	return j.Metadata.Generation == change.Generation && j.Metadata.Annotations.Operation != operation && (j.Spec.Suspend != nil && *j.Spec.Suspend) != change.Suspended
}

func (j suspensionCronJob) matchesSuspension(change provider.CronJobSuspensionChange, operation string) bool {
	return j.Metadata.Generation == change.Generation+1 && j.Metadata.Annotations.Operation == operation && j.Spec.Suspend != nil && *j.Spec.Suspend == change.Suspended
}
