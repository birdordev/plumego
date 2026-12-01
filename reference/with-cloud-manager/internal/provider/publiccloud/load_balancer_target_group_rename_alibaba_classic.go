package publiccloud

import (
	"context"
	"net/url"

	"with-cloud-manager/internal/provider"
)

func (c *Client) readAlibabaClassicTargetGroup(ctx context.Context, region, parentID, groupID string) (exclusiveLoadBalancerGroup, error) {
	result, err := c.describeAlibabaClassicTargetGroup(ctx, region, parentID, groupID)
	if err != nil {
		return exclusiveLoadBalancerGroup{}, err
	}
	if result.VServerGroupName == nil {
		return exclusiveLoadBalancerGroup{}, invalidLoadBalancerBackend()
	}
	return exclusiveLoadBalancerGroup{name: *result.VServerGroupName, ready: true}, nil
}

func (c *Client) renameAlibabaClassicTargetGroup(ctx context.Context, region string, target provider.LoadBalancerRename) (string, error) {
	query := url.Values{"RegionId": {region}, "VServerGroupId": {target.TargetGroupID}, "VServerGroupName": {target.Name}}
	var result struct{ Code, RequestId, VServerGroupId, VServerGroupName string }
	if err := c.alibaba(ctx, alibabaClassicLBEndpoint(region), "SetVServerGroupAttribute", "2014-05-15", query, &result); err != nil {
		return "", err
	}
	if result.Code != "" {
		return "", c.codeFailure(result.Code)
	}
	if result.VServerGroupId != target.TargetGroupID || result.VServerGroupName != target.Name {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return loadBalancerRenameReceipt(result.RequestId)
}
