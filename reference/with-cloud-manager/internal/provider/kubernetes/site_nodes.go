package kubernetes

import (
	"context"
	"net/url"
	"strconv"

	"with-cloud-manager/internal/provider"
)

const maxNodePages = 32

type nodePage struct {
	typeMeta
	Metadata listMetadata `json:"metadata"`
	Items    []nodeObject `json:"items"`
}

type nodeObject struct {
	typeMeta
	Metadata struct {
		objectMeta
		DeletionTimestamp string `json:"deletionTimestamp"`
		Annotations       struct {
			SchedulingOperation string `json:"cloud-manager.plumego.io/node-scheduling-operation"`
		} `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		Unschedulable bool `json:"unschedulable"`
	} `json:"spec"`
	Status struct {
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
		Capacity    map[string]string `json:"capacity"`
		Allocatable map[string]string `json:"allocatable"`
		NodeInfo    struct {
			KubeletVersion string `json:"kubeletVersion"`
		} `json:"nodeInfo"`
	} `json:"status"`
}

func (s *Site) ReadClusterNodes(ctx context.Context, scope provider.Scope, clusterID string) ([]provider.ClusterNode, error) {
	if scope.Provider != provider.KubernetesSite || scope.Kind != provider.KubernetesCluster ||
		scope.RemoteIdentity != s.Identity() || scope.Region != s.site || clusterID != s.config.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	items, err := s.listNodes(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Site) listNodes(ctx context.Context) ([]provider.ClusterNode, error) {
	query := url.Values{"limit": {strconv.Itoa(pageSize)}}
	seen := make(map[string]struct{}, maxNodePages)
	budget := newObservationBudget()
	items := make([]provider.ClusterNode, 0)
	var version string
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	for range maxNodePages {
		var page nodePage
		if err := s.get(ctx, "/api/v1/nodes", query, maxPageBytes, budget, &page); err != nil {
			return nil, err
		}
		if page.Version != "v1" || page.Kind != "NodeList" || !validResourceVersion(page.Metadata.ResourceVersion) ||
			(version != "" && version != page.Metadata.ResourceVersion) || page.Items == nil || len(page.Items) > pageSize ||
			len(items)+len(page.Items) > provider.MaxClusterNodes {
			return nil, invalid
		}
		version = page.Metadata.ResourceVersion
		for _, object := range page.Items {
			node, ok := object.project()
			if !ok {
				return nil, invalid
			}
			items = append(items, node)
		}
		cursor := page.Metadata.Continue
		if cursor == "" {
			if err := provider.NormalizeClusterNodes(items); err != nil {
				return nil, err
			}
			return items, nil
		}
		if _, duplicate := seen[cursor]; duplicate || !validOpaque(cursor, maxCursorSize) {
			return nil, invalid
		}
		seen[cursor] = struct{}{}
		query.Set("continue", cursor)
	}
	return nil, invalid
}

func (o nodeObject) project() (provider.ClusterNode, bool) {
	if (o.Version != "" && o.Version != "v1") || (o.Kind != "" && o.Kind != "Node") || o.Metadata.Namespace != "" {
		return provider.ClusterNode{}, false
	}
	node := provider.ClusterNode{UID: o.Metadata.UID, Name: o.Metadata.Name, Unschedulable: o.Spec.Unschedulable,
		Kubelet: o.Status.NodeInfo.KubeletVersion, Capacity: nodeResources(o.Status.Capacity), Allocatable: nodeResources(o.Status.Allocatable)}
	for _, condition := range o.Status.Conditions {
		var value *string
		switch condition.Type {
		case "Ready":
			value = &node.Ready
		case "MemoryPressure":
			value = &node.Conditions.MemoryPressure
		case "DiskPressure":
			value = &node.Conditions.DiskPressure
		case "PIDPressure":
			value = &node.Conditions.PIDPressure
		case "NetworkUnavailable":
			value = &node.Conditions.NetworkUnavailable
		default:
			continue
		}
		if *value != "" || condition.Status == "" {
			return provider.ClusterNode{}, false
		}
		*value = condition.Status
	}
	if node.Ready == "" {
		node.Ready = "Unknown"
	}
	return node, true
}

func nodeResources(resources map[string]string) provider.NodeResources {
	return provider.NodeResources{CPU: resources["cpu"], Memory: resources["memory"], Pods: resources["pods"], Storage: resources["ephemeral-storage"]}
}
