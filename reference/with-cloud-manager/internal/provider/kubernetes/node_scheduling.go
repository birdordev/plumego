package kubernetes

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"

	"with-cloud-manager/internal/provider"
)

const nodeSchedulingAnnotation = "cloud-manager.plumego.io/node-scheduling-operation"

type NodeSchedulingWriter struct {
	Token          string
	ServiceAccount *ServiceAccountBinding
	Names          []string
}

type NodeSchedulingClient struct {
	reader, writer *Client
	allowed        map[string]struct{}
}

var _ provider.NodeScheduler = (*NodeSchedulingClient)(nil)

func NewNodeSchedulingClient(reader Config, writer *NodeSchedulingWriter) (*NodeSchedulingClient, error) {
	readClient, err := NewClient(reader)
	if err != nil {
		return nil, err
	}
	client := &NodeSchedulingClient{reader: readClient}
	if writer == nil {
		return client, nil
	}
	writeConfig, err := readClient.config.WithBearerCredential(writer.Token, "", writer.ServiceAccount)
	if err != nil {
		return nil, err
	}
	if len(writer.Names) == 0 || len(writer.Names) > provider.MaxClusterNodes || !readClient.config.IndependentBearerCredential(writeConfig) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	client.allowed = make(map[string]struct{}, len(writer.Names))
	for _, name := range writer.Names {
		if _, duplicate := client.allowed[name]; duplicate || !provider.ValidWorkloadName(name) {
			return nil, &provider.Failure{Kind: provider.Unauthorized}
		}
		client.allowed[name] = struct{}{}
	}
	client.writer, err = NewClient(writeConfig)
	if err != nil {
		return nil, err
	}
	return client, nil
}

func (c *NodeSchedulingClient) CloseIdleConnections() {
	c.reader.CloseIdleConnections()
	if c.writer != nil {
		c.writer.CloseIdleConnections()
	}
}

func (c *NodeSchedulingClient) PrepareNodeScheduling(ctx context.Context, change provider.NodeSchedulingChange,
	dispatch provider.NodeSchedulingDispatch,
) (func(context.Context) (string, error), error) {
	if c.writer == nil {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	operation := dispatch.OperationID
	if _, allowed := c.allowed[change.Name]; !allowed || !change.Valid() || !provider.ValidWorkloadUID(operation) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := c.checkNodeSchedulingVersion(ctx, dispatch.KubernetesVersion); err != nil {
		return nil, err
	}
	node, state, err := c.readNode(ctx, change)
	if err != nil {
		return nil, err
	}
	if state.Unschedulable == change.Unschedulable || (!change.Unschedulable && state.Ready != "True") ||
		node.Metadata.Annotations.SchedulingOperation == operation {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err := c.writer.checkIdentity(ctx); err != nil {
		return nil, err
	}
	version := node.Metadata.ResourceVersion
	body, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"uid": change.UID, "resourceVersion": version,
			"annotations": map[string]string{nodeSchedulingAnnotation: operation}},
		"spec": map[string]bool{"unschedulable": change.Unschedulable},
	})
	if err != nil {
		return nil, err
	}
	var sent atomic.Bool
	return func(ctx context.Context) (string, error) {
		if !sent.CompareAndSwap(false, true) {
			return "", &provider.Failure{Kind: provider.PreconditionFailed}
		}
		if err := c.checkNodeSchedulingVersion(ctx, dispatch.KubernetesVersion); err != nil {
			return "", &provider.Failure{Kind: provider.PreconditionFailed}
		}
		if dispatch.BeforeWrite != nil {
			if err := dispatch.BeforeWrite(ctx); err != nil {
				return "", err
			}
		}
		return "", c.patchNodeScheduling(ctx, change, operation, version, body)
	}, nil
}

func (c *NodeSchedulingClient) checkNodeSchedulingVersion(ctx context.Context, expected string) error {
	if expected == "" {
		return nil
	}
	version, err := c.reader.readGitVersion(ctx)
	if err != nil {
		return err
	}
	if version != expected {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}

func (c *NodeSchedulingClient) patchNodeScheduling(ctx context.Context, change provider.NodeSchedulingChange, operation, version string, body []byte) error {
	resp, err := c.writer.sendKubernetesJSON(ctx, http.MethodPatch, nodeObjectPath(change), nil, body, mergePatchJSON, http.StatusOK)
	if err != nil {
		if provider.IsFailure(err, provider.PreconditionFailed) || provider.IsFailure(err, provider.Unauthorized) ||
			provider.IsFailure(err, provider.Throttled) {
			return err
		}
		return &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	defer func() { _ = resp.Body.Close() }()
	var saved nodeObject
	if decodeKubernetesJSON(resp.Body, maxPageBytes, &saved) != nil {
		return &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	state, err := validateMaintenanceNode(saved, change)
	if err != nil || saved.Metadata.ResourceVersion == version ||
		saved.Metadata.Annotations.SchedulingOperation != operation || state.Unschedulable != change.Unschedulable {
		return &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return nil
}

func (c *NodeSchedulingClient) ObserveNodeScheduling(ctx context.Context, change provider.NodeSchedulingChange, operation string) (provider.ActionResult, error) {
	if !change.Valid() || !provider.ValidWorkloadUID(operation) {
		return "", &provider.Failure{Kind: provider.Unauthorized}
	}
	node, state, err := c.readNode(ctx, change)
	if err != nil {
		return "", err
	}
	if node.Metadata.Annotations.SchedulingOperation == operation && state.Unschedulable == change.Unschedulable &&
		(change.Unschedulable || state.Ready == "True") {
		return provider.ActionSucceeded, nil
	}
	return provider.ActionPending, nil
}

func (c *NodeSchedulingClient) ReadNodeSchedulingEvidence(ctx context.Context, change provider.NodeSchedulingChange, operation string) (provider.NodeSchedulingObservation, string, error) {
	var observation provider.NodeSchedulingObservation
	if !change.Valid() || !provider.ValidWorkloadUID(operation) {
		return observation, "", &provider.Failure{Kind: provider.PreconditionFailed}
	}
	version, err := c.reader.readGitVersion(ctx)
	if err != nil {
		return observation, "", err
	}
	node, state, err := c.readNode(ctx, change)
	if err != nil {
		return observation, "", err
	}
	confirmed, err := c.reader.readGitVersion(ctx)
	if err != nil {
		return observation, "", err
	}
	if confirmed != version {
		return observation, "", &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err := c.reader.checkIdentity(ctx); err != nil {
		return observation, "", err
	}
	// 只归档本系统生成的操作标识，避免回显任意注解内容。
	if node.Metadata.Annotations.SchedulingOperation != operation {
		operation = ""
	}
	return provider.NodeSchedulingObservation{UID: state.UID, Name: state.Name, Unschedulable: &state.Unschedulable,
		Operation: operation, Ready: state.Ready}, version, nil
}

func (c *NodeSchedulingClient) readNode(ctx context.Context, change provider.NodeSchedulingChange) (nodeObject, provider.ClusterNode, error) {
	var node nodeObject
	if err := c.reader.checkIdentity(ctx); err != nil {
		return node, provider.ClusterNode{}, err
	}
	if err := c.reader.get(ctx, nodeObjectPath(change), nil, maxPageBytes, newObservationBudget(), &node); err != nil {
		return node, provider.ClusterNode{}, err
	}
	state, err := validateMaintenanceNode(node, change)
	if err != nil {
		return nodeObject{}, provider.ClusterNode{}, err
	}
	if err := c.reader.checkIdentity(ctx); err != nil {
		return nodeObject{}, provider.ClusterNode{}, err
	}
	return node, state, nil
}

func validateMaintenanceNode(node nodeObject, change provider.NodeSchedulingChange) (provider.ClusterNode, error) {
	state, projected := node.project()
	if node.Kind != "Node" || node.Version != "v1" || !projected || !state.Valid() ||
		!validResourceVersion(node.Metadata.ResourceVersion) {
		return provider.ClusterNode{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if state.UID != change.UID || state.Name != change.Name || node.Metadata.DeletionTimestamp != "" {
		return provider.ClusterNode{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return state, nil
}

func nodeObjectPath(change provider.NodeSchedulingChange) string {
	return "/api/v1/nodes/" + change.Name
}
