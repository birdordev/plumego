package publiccloud

import (
	"context"
	"net/url"
	"strconv"

	"with-cloud-manager/internal/provider"
)

func (c *Client) readAlibabaClassicListener(ctx context.Context, region string, target provider.LoadBalancerRename) (string, bool, error) {
	protocol, port, ok := provider.AlibabaClassicListenerAddress(target.ID, target.ListenerID)
	if !ok {
		return "", false, &provider.Failure{Kind: provider.Unsupported}
	}
	var result struct {
		Code, LoadBalancerId, RegionId, Status string
		Description                            *string
		ListenerPort                           int
	}
	query := url.Values{"RegionId": {region}, "LoadBalancerId": {target.ID}, "ListenerPort": {strconv.Itoa(port)}}
	if err := c.alibaba(ctx, alibabaClassicLBEndpoint(region), "DescribeLoadBalancer"+protocol+"ListenerAttribute", "2014-05-15", query, &result); err != nil {
		return "", false, err
	}
	if result.Code != "" {
		return "", false, c.codeFailure(result.Code)
	}
	if result.LoadBalancerId != target.ID || result.ListenerPort != port || result.Description == nil || result.Status == "" ||
		(result.RegionId != "" && result.RegionId != region) {
		return "", false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return *result.Description, result.Status == "running" || result.Status == "stopped", nil
}

func (c *Client) renameAlibabaClassicListener(ctx context.Context, region string, target provider.LoadBalancerRename) (string, error) {
	protocol, port, ok := provider.AlibabaClassicListenerAddress(target.ID, target.ListenerID)
	if !ok {
		return "", &provider.Failure{Kind: provider.Unsupported}
	}
	query := url.Values{"RegionId": {region}, "LoadBalancerId": {target.ID}, "ListenerPort": {strconv.Itoa(port)}, "Description": {target.Name}}
	var result struct{ Code, RequestId string }
	if err := c.alibaba(ctx, alibabaClassicLBEndpoint(region), "SetLoadBalancer"+protocol+"ListenerAttribute", "2014-05-15", query, &result); err != nil {
		return "", err
	}
	if result.Code != "" {
		return "", c.codeFailure(result.Code)
	}
	return loadBalancerRenameReceipt(result.RequestId)
}
