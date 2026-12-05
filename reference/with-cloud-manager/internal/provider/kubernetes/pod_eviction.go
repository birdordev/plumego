package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"with-cloud-manager/internal/provider"
)

const podEvictionTimeout = 25 * time.Second

type PodEvictionWriter struct {
	Token          string
	ServiceAccount *ServiceAccountBinding
	Namespaces     []string
	Nodes          []string
}

type PodEvictionClient struct {
	reader *Site
	writer *Client
	nodes  map[string]struct{}
}

var _ provider.PodEvictor = (*PodEvictionClient)(nil)

func NewPodEvictionClient(config Config, site string, writer *PodEvictionWriter) (*PodEvictionClient, error) {
	reader, err := NewSite(config, site, "")
	if err != nil {
		return nil, err
	}
	client := &PodEvictionClient{reader: reader}
	if writer == nil {
		return client, nil
	}
	writeConfig, err := reader.config.WithBearerCredential(writer.Token, "", writer.ServiceAccount)
	if err != nil {
		return nil, err
	}
	if len(writer.Nodes) == 0 || len(writer.Nodes) > provider.MaxClusterNodes || !reader.config.IndependentBearerCredential(writeConfig) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	client.nodes = make(map[string]struct{}, len(writer.Nodes))
	for _, node := range writer.Nodes {
		if _, duplicate := client.nodes[node]; duplicate || !provider.ValidWorkloadName(node) {
			return nil, &provider.Failure{Kind: provider.Unauthorized}
		}
		client.nodes[node] = struct{}{}
	}
	for _, namespace := range writer.Namespaces {
		if !slices.Contains(config.Namespaces, namespace) {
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

func (c *PodEvictionClient) CloseIdleConnections() {
	c.reader.CloseIdleConnections()
	if c.writer != nil {
		c.writer.CloseIdleConnections()
	}
}

func (c *PodEvictionClient) PreviewNodeDrain(ctx context.Context, target provider.NodeDrainTarget) (provider.NodeDrainPreview, error) {
	return c.reader.PreviewNodeDrain(ctx, target)
}

func (c *PodEvictionClient) PreparePodEviction(parent context.Context, target provider.PodEvictionTarget, authorizeWrite func(context.Context) error) (func(context.Context) error, error) {
	if c.writer == nil {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	if _, allowed := c.nodes[target.Node.Name]; !target.Valid() || !allowed ||
		!slices.Contains(c.writer.config.Namespaces, target.Namespace) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	ctx, cancel := context.WithTimeout(parent, podEvictionTimeout)
	defer cancel()
	if err := c.checkCordonedNode(ctx, target.Node); err != nil {
		return nil, err
	}
	pod, err := c.readPod(ctx, target)
	if err != nil {
		return nil, err
	}
	disposition, _ := drainPodDisposition(pod, target.Node)
	if pod.Metadata.UID != target.UID || pod.Spec.NodeName != target.Node.Name || disposition != provider.DrainEligible {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	owner, _ := controllingDrainOwner(pod)
	if err := c.checkPodOwner(ctx, target.Namespace, owner); err != nil {
		return nil, err
	}
	if err := c.checkEvictionStorage(ctx, pod, target); err != nil {
		return nil, err
	}
	body, err := encodePodEviction(target, pod.Metadata.ResourceVersion)
	if err != nil {
		return nil, err
	}
	var dispatched atomic.Bool
	return func(parent context.Context) error {
		if !dispatched.CompareAndSwap(false, true) {
			return &provider.Failure{Kind: provider.PreconditionFailed}
		}
		ctx, cancel := context.WithTimeout(parent, podEvictionTimeout)
		defer cancel()
		if err := c.checkPodEvictionDispatch(ctx, target, pod, owner, authorizeWrite); err != nil {
			return errors.Join(provider.ErrPodEvictionNotSent, err)
		}
		return c.sendPodEviction(ctx, target, body)
	}, nil
}

func (c *PodEvictionClient) checkPodEvictionDispatch(ctx context.Context, target provider.PodEvictionTarget,
	pod drainPod, owner drainOwnerReference, authorizeWrite func(context.Context) error) error {
	if err := c.checkCordonedNode(ctx, target.Node); err != nil {
		return err
	}
	if err := c.checkPodOwner(ctx, target.Namespace, owner); err != nil {
		return err
	}
	if target.KubernetesVersion != "" {
		if _, err := c.reader.matchWorkloadGitVersion(ctx, target.KubernetesVersion); err != nil {
			return err
		}
	}
	if err := c.writer.checkIdentity(ctx); err != nil {
		return err
	}
	if target.StorageFingerprint != "" {
		if err := c.checkEvictionStorage(ctx, pod, target); err != nil {
			return err
		}
	}
	if authorizeWrite != nil {
		if err := authorizeWrite(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (c *PodEvictionClient) checkCordonedNode(ctx context.Context, target provider.NodeDrainTarget) error {
	if err := c.reader.checkIdentity(ctx); err != nil {
		return err
	}
	node, err := c.reader.readDrainNode(ctx, newObservationBudget(), target)
	if err != nil {
		return err
	}
	if !node.Unschedulable {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}

func (c *PodEvictionClient) ObservePodEviction(parent context.Context, target provider.PodEvictionTarget) (provider.PodEvictionObservation, error) {
	if !target.Valid() || !slices.Contains(c.reader.config.Namespaces, target.Namespace) {
		return "", &provider.Failure{Kind: provider.Unauthorized}
	}
	ctx, cancel := context.WithTimeout(parent, podEvictionTimeout)
	defer cancel()
	if err := c.reader.checkIdentity(ctx); err != nil {
		return "", err
	}
	if _, err := c.reader.readDrainNode(ctx, newObservationBudget(), target.Node); err != nil {
		return "", err
	}
	pod, err := c.readPod(ctx, target)
	if err != nil && !provider.IsFailure(err, provider.Absent) {
		return "", err
	}
	if err := c.reader.checkIdentity(ctx); err != nil {
		return "", err
	}
	if provider.IsFailure(err, provider.Absent) || pod.Metadata.UID != target.UID {
		return provider.EvictionPodAbsent, nil
	}
	if pod.Spec.NodeName != target.Node.Name {
		return "", &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if pod.Metadata.DeletionTimestamp != "" {
		return provider.EvictionPodTerminating, nil
	}
	return provider.EvictionPodPresent, nil
}

func podEvictionObjectPath(target provider.PodEvictionTarget) string {
	return "/api/v1/namespaces/" + target.Namespace + "/pods/" + target.Name
}

func (c *PodEvictionClient) readPod(ctx context.Context, target provider.PodEvictionTarget) (drainPod, error) {
	var pod drainPod
	if err := c.reader.get(ctx, podEvictionObjectPath(target), nil, maxPageBytes, nil, &pod); err != nil {
		return drainPod{}, err
	}
	if pod.Version != "v1" || pod.Kind != "Pod" || pod.Metadata.Name != target.Name || pod.Metadata.Namespace != target.Namespace ||
		!provider.ValidWorkloadUID(pod.Metadata.UID) || !validResourceVersion(pod.Metadata.ResourceVersion) {
		return drainPod{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return pod, nil
}

func encodePodEviction(target provider.PodEvictionTarget, version string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"apiVersion": "policy/v1", "kind": "Eviction",
		"metadata":      map[string]string{"namespace": target.Namespace, "name": target.Name},
		"deleteOptions": map[string]any{"preconditions": map[string]string{"uid": target.UID, "resourceVersion": version}},
	})
}

func (c *PodEvictionClient) sendPodEviction(ctx context.Context, target provider.PodEvictionTarget, body []byte) error {
	resp, err := c.writer.sendKubernetesJSON(ctx, http.MethodPost, podEvictionObjectPath(target)+"/eviction", nil, body,
		"application/json", http.StatusOK, http.StatusCreated)
	if err != nil {
		var failure *provider.Failure
		if errors.As(err, &failure) {
			switch failure.HTTPStatus {
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
				return failure
			case http.StatusNotFound, http.StatusConflict, http.StatusBadRequest, http.StatusUnprocessableEntity:
				return &provider.Failure{Kind: provider.PreconditionFailed, HTTPStatus: failure.HTTPStatus}
			}
		}
		return &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	defer func() { _ = resp.Body.Close() }()
	var result struct {
		typeMeta
		Status   string     `json:"status"`
		Code     int        `json:"code"`
		Metadata objectMeta `json:"metadata"`
	}
	if decodeKubernetesJSON(resp.Body, 64<<10, &result) == nil {
		if result.Version == "v1" && result.Kind == "Status" && result.Status == "Success" &&
			(result.Code == 0 || result.Code == http.StatusOK || result.Code == http.StatusCreated) {
			return nil
		}
		if result.Version == "policy/v1" && result.Kind == "Eviction" &&
			result.Metadata.Namespace == target.Namespace && result.Metadata.Name == target.Name {
			return nil
		}
	}
	return &provider.Failure{Kind: provider.OutcomeUnknown}
}
