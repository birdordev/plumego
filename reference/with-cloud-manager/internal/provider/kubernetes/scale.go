package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"with-cloud-manager/internal/provider"
)

type ScaleClient struct {
	reader, writer   *Client
	maxReplicas      int
	allowScaleToZero bool
}

type ScaleWriterConfig struct {
	Config
	MaxReplicas      int
	AllowScaleToZero bool
}

func NewScaleClient(reader Config, writer *ScaleWriterConfig) (*ScaleClient, error) {
	if writer != nil && (writer.MaxReplicas < 1 || writer.MaxReplicas > provider.MaxWorkloadScaleReplicas) {
		return nil, errors.New("invalid Kubernetes workload scale limit")
	}
	readClient, err := NewClient(reader)
	if err != nil {
		return nil, err
	}
	client := &ScaleClient{reader: readClient}
	if writer != nil {
		client.writer, err = NewClient(writer.Config)
		if err != nil {
			return nil, err
		}
		if !readClient.config.IndependentBearerCredential(client.writer.config) {
			return nil, &provider.Failure{Kind: provider.Unauthorized}
		}
		client.maxReplicas, client.allowScaleToZero = writer.MaxReplicas, writer.AllowScaleToZero
	}
	return client, nil
}

func (c *ScaleClient) CloseIdleConnections() {
	c.reader.CloseIdleConnections()
	if c.writer != nil {
		c.writer.CloseIdleConnections()
	}
}

type scaleObject struct {
	typeMeta
	Metadata objectMeta            `json:"metadata"`
	Spec     *scaleSubresourceSpec `json:"spec"`
}

type scaleSubresourceSpec struct {
	Replicas *int `json:"replicas"`
}

func (s *scaleSubresourceSpec) UnmarshalJSON(data []byte) error {
	type wireScaleSpec scaleSubresourceSpec
	// Kubernetes 在期望副本数为零时可以省略 replicas。显式 null 仍保留为 nil。
	spec := wireScaleSpec{Replicas: new(int)}
	if err := json.Unmarshal(data, &spec); err != nil {
		return err
	}
	*s = scaleSubresourceSpec(spec)
	return nil
}

func (c *Client) readScale(ctx context.Context, change provider.WorkloadScaleChange) (string, scaleObject, error) {
	if !change.Valid() || !slices.Contains(c.config.Namespaces, change.Namespace) {
		return "", scaleObject{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	path := workloadObjectPath(change.WorkloadScaleTarget) + "/scale"
	if err := c.checkIdentity(ctx); err != nil {
		return "", scaleObject{}, err
	}
	var scale scaleObject
	if err := c.get(ctx, path, nil, 64<<10, nil, &scale); err != nil {
		return "", scaleObject{}, err
	}
	if err := validateScale(scale, change); err != nil {
		return "", scaleObject{}, err
	}
	return path, scale, nil
}

func validateScale(scale scaleObject, change provider.WorkloadScaleChange) error {
	meta := scale.Metadata
	if scale.Kind != "Scale" || scale.Version != "autoscaling/v1" || meta.Namespace != change.Namespace || meta.Name != change.Name ||
		!validResourceVersion(meta.ResourceVersion) || scale.Spec == nil || scale.Spec.Replicas == nil ||
		*scale.Spec.Replicas < 0 || *scale.Spec.Replicas > 1_000_000 {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	if meta.UID != change.UID {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}

func (c *ScaleClient) PrepareWorkloadScale(ctx context.Context, change provider.WorkloadScaleChange, dispatch provider.WorkloadDispatch) (func(context.Context) (string, error), error) {
	path, scale, err := c.checkManualScale(ctx, change)
	if err != nil {
		return nil, err
	}
	scale.Spec.Replicas = &change.Desired
	body, err := json.Marshal(scale)
	if err != nil {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return func(ctx context.Context) (string, error) {
		if err := c.reader.authorizeWorkloadDispatch(ctx, dispatch); err != nil {
			return "", err
		}
		resp, err := c.writer.sendJSON(ctx, http.MethodPut, path, nil, body)
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		var saved scaleObject
		bounded := &io.LimitedReader{R: resp.Body, N: (64 << 10) + 1}
		decoder := json.NewDecoder(bounded)
		if decoder.Decode(&saved) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || bounded.N == 0 ||
			validateScale(saved, change) != nil || *saved.Spec.Replicas != change.Desired {
			return "", &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return "", nil
	}, nil
}

func (c *ScaleClient) checkManualScale(ctx context.Context, change provider.WorkloadScaleChange) (string, scaleObject, error) {
	if c.writer == nil {
		return "", scaleObject{}, &provider.Failure{Kind: provider.Unsupported}
	}
	if !change.Valid() || !slices.Contains(c.writer.config.Namespaces, change.Namespace) {
		return "", scaleObject{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	if change.Desired > c.maxReplicas {
		return "", scaleObject{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if change.Desired == 0 && !c.allowScaleToZero {
		return "", scaleObject{}, &provider.Failure{Kind: provider.WorkloadScaleZeroDisabled}
	}
	path, scale, err := c.reader.readScale(ctx, change)
	if err != nil {
		return "", scaleObject{}, err
	}
	if *scale.Spec.Replicas != change.Current {
		return "", scaleObject{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err := c.writer.checkIdentity(ctx); err != nil {
		return "", scaleObject{}, err
	}
	if err := c.writer.requireManualScale(ctx, change.WorkloadScaleTarget); err != nil {
		return "", scaleObject{}, err
	}
	if change.Desired == 0 && change.Kind == "StatefulSet" {
		if err := c.writer.checkStatefulSetVolumeRetention(ctx, path, scale.Metadata); err != nil {
			return "", scaleObject{}, err
		}
	}
	return path, scale, nil
}

func (c *ScaleClient) ObserveWorkloadScale(ctx context.Context, change provider.WorkloadScaleChange) (provider.ActionResult, error) {
	_, scale, err := c.reader.readScale(ctx, change)
	if err != nil {
		return "", err
	}
	switch *scale.Spec.Replicas {
	case change.Desired:
		return provider.ActionSucceeded, nil
	case change.Current:
		return provider.ActionPending, nil
	default:
		return "", &provider.Failure{Kind: provider.PreconditionFailed}
	}
}
