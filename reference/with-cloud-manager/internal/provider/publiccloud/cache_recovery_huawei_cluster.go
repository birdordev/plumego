package publiccloud

import (
	"cmp"
	"context"
	"slices"
	"time"

	"with-cloud-manager/internal/provider"
)

type huaweiCacheMetricDimension struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type huaweiCacheClusterNode struct {
	LogicalID  string `json:"logical_node_id"`
	PhysicalID string `json:"node_id"`
	Group      string `json:"group_id"`
	Role       string `json:"node_role"`
	Type       string `json:"node_type"`
	Zone       string `json:"az_code"`
	Status     string
	Dimensions []huaweiCacheMetricDimension
}

type huaweiCacheNodeIdentity struct {
	logical, physical, group, role, metric string
}

func (c *Client) readHuaweiCacheClusterNodes(ctx context.Context, region string, instance huaweiCacheRecoveryInstance) ([]huaweiCacheNodeIdentity, error) {
	endpoint := c.huaweiCacheImportEndpoint(region, "/instances/"+instance.ID+"/logical-nodes")
	var result struct {
		InstanceID string `json:"instance_id"`
		Total      int
		Nodes      []huaweiCacheClusterNode
	}
	if err := c.readHuawei(ctx, endpoint, &result); err != nil {
		return nil, err
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if result.InstanceID != instance.ID || result.Total != len(result.Nodes) || result.Total < instance.Shards || result.Total > 2048 || len(instance.Zones) != 1 {
		return nil, invalid
	}
	logical, physical, metrics := make(map[string]struct{}), make(map[string]struct{}), make(map[string]struct{})
	type shardCount struct{ masters, nodes int }
	groups := make(map[string]shardCount, instance.Shards)
	nodes := make([]huaweiCacheNodeIdentity, 0, result.Total)
	for _, node := range result.Nodes {
		if node.Status != "Active" || node.Zone != instance.Zones[0] || !resourceID.MatchString(node.LogicalID) || !resourceID.MatchString(node.PhysicalID) {
			return nil, invalid
		}
		if _, exists := logical[node.LogicalID]; exists {
			return nil, invalid
		}
		if _, exists := physical[node.PhysicalID]; exists {
			return nil, invalid
		}
		logical[node.LogicalID], physical[node.PhysicalID] = struct{}{}, struct{}{}
		identity := huaweiCacheNodeIdentity{logical: node.LogicalID, physical: node.PhysicalID, group: node.Group, role: node.Type}
		if node.Role == "redis-proxy" && node.Type == "proxy" && instance.Mode == provider.HuaweiCacheProxy {
			nodes = append(nodes, identity)
			continue
		}
		metric := huaweiCacheNodeMetric(instance.ID, node.Dimensions)
		if !resourceID.MatchString(node.Group) || node.Role != "redis-server" || (node.Type != "master" && node.Type != "slave") || metric == "" {
			return nil, invalid
		}
		if _, exists := metrics[metric]; exists {
			return nil, invalid
		}
		metrics[metric] = struct{}{}
		group := groups[node.Group]
		group.nodes++
		if node.Type == "master" {
			group.masters++
		}
		groups[node.Group] = group
		identity.metric = metric
		nodes = append(nodes, identity)
	}
	if len(groups) != instance.Shards {
		return nil, invalid
	}
	for _, group := range groups {
		if group.masters != 1 || group.nodes != instance.Replicas {
			return nil, invalid
		}
	}
	slices.SortFunc(nodes, func(a, b huaweiCacheNodeIdentity) int { return cmp.Compare(a.logical, b.logical) })
	return nodes, nil
}

func huaweiCacheNodeMetric(instance string, dimensions []huaweiCacheMetricDimension) string {
	if len(dimensions) != 2 {
		return ""
	}
	var owner, node string
	for _, dimension := range dimensions {
		switch dimension.Name {
		case "dcs_instance_id":
			owner = dimension.Value
		case "dcs_cluster_redis_node":
			node = dimension.Value
		}
	}
	if owner != instance || !resourceID.MatchString(node) {
		return ""
	}
	return node
}

func (c *Client) verifyHuaweiCacheProxyPair(ctx context.Context, region string, spec provider.CacheRecovery) (time.Time, error) {
	stamp, err := c.verifyHuaweiCacheProxyConfiguration(ctx, region, spec.SourceID, spec.ProxyMultiDB)
	if err != nil {
		return time.Time{}, err
	}
	_, err = c.verifyHuaweiCacheProxyConfiguration(ctx, region, spec.DestinationID, spec.ProxyMultiDB)
	return stamp, err
}

func (c *Client) verifyHuaweiCacheProxyConfiguration(ctx context.Context, region, id string, multiDB bool) (time.Time, error) {
	endpoint := c.huaweiCacheImportEndpoint(region, "/instances/"+id+"/configs")
	var result struct {
		ID          string `json:"instance_id"`
		ConfigTime  string `json:"config_time"`
		ConfigState string `json:"config_status"`
		Status      string
		Parameters  []struct {
			Name  string `json:"param_name"`
			Value string `json:"param_value"`
		} `json:"redis_config"`
	}
	if err := c.readHuawei(ctx, endpoint, &result); err != nil {
		return time.Time{}, err
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if result.ID != id || len(result.Parameters) == 0 || len(result.Parameters) > 1024 {
		return time.Time{}, invalid
	}
	when, err := time.Parse(time.RFC3339Nano, result.ConfigTime)
	if err != nil || when.After(time.Now()) || result.ConfigState != "SUCCESS" || result.Status != "RUNNING" {
		return time.Time{}, &provider.Failure{Kind: provider.CreationBlocked}
	}
	var found bool
	for _, param := range result.Parameters {
		if param.Name != "multi-db" {
			continue
		}
		if found || (param.Value != "yes" && param.Value != "no") {
			return time.Time{}, invalid
		}
		if (param.Value == "yes") != multiDB {
			return time.Time{}, &provider.Failure{Kind: provider.CreationBlocked}
		}
		found = true
	}
	if !found {
		return time.Time{}, invalid
	}
	return when, nil
}
