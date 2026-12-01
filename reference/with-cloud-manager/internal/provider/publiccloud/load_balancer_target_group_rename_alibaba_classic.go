package publiccloud

import (
	"context"
	"net/url"

	"with-cloud-manager/internal/provider"
)

func (c *Client) readAlibabaClassicTargetGroup(ctx context.Context, region, parentID, groupID string) (exclusiveLoadBalancerGroup, error) {
	if !validLaunchID(parentID, "lb-") || !validLaunchID(groupID, "rsp-") {
		return exclusiveLoadBalancerGroup{}, &provider.Failure{Kind: provider.Unsupported}
	}
	query := url.Values{"RegionId": {region}, "VServerGroupId": {groupID}}
	var result struct {
		Code, LoadBalancerId, VServerGroupId string
		VServerGroupName                     *string
	}
	if err := c.alibaba(ctx, alibabaClassicLBEndpoint(region), "DescribeVServerGroupAttribute", "2014-05-15", query, &result); err != nil {
		return exclusiveLoadBalancerGroup{}, err
	}
	if result.Code != "" {
		return exclusiveLoadBalancerGroup{}, c.codeFailure(result.Code)
	}
	if result.LoadBalancerId != parentID || result.VServerGroupId != groupID || result.VServerGroupName == nil {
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
