package publiccloud

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
)

func (c *Client) PrepareLoadBalancerTLSPolicy(ctx context.Context, scope provider.Scope, change provider.LoadBalancerTLSPolicyChange) (func(context.Context) (string, error), error) {
	if !c.profile.AllowLoadBalancerTLSPolicy {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	policy, ready, err := c.readLoadBalancerTLSPolicy(ctx, scope, change)
	if provider.IsFailure(err, provider.Absent) || (err == nil && (!ready || policy != change.CurrentPolicy)) {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err != nil {
		return nil, err
	}
	if c.name == provider.HuaweiECS && !provider.HuaweiBuiltinLoadBalancerPolicy(change.Policy) {
		if err := c.checkHuaweiListenerPolicyTarget(ctx, scope.Region, change.Policy); err != nil {
			return nil, err
		}
	}
	if c.name == provider.TencentCVM {
		if err := c.checkTencentCLBTLSPreflight(ctx, scope.Region, change); err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context) (string, error) {
		writer := c.writeRequestClient()
		if writer.name == provider.TencentCVM {
			return writer.writeTencentCLBTLSBinding(ctx, scope.Region, change)
		}
		if writer.name == provider.HuaweiECS {
			return writer.writeHuaweiListenerPolicy(ctx, scope.Region, change)
		}
		return writer.writeAlibabaListenerPolicy(ctx, scope.Region, change)
	}, nil
}

func (c *Client) ObserveLoadBalancerTLSPolicy(ctx context.Context, scope provider.Scope, change provider.LoadBalancerTLSPolicyChange, receipt string) (provider.ActionResult, error) {
	policy, ready, err := c.readLoadBalancerTLSPolicy(ctx, scope, change)
	if err != nil {
		return "", err
	}
	if receipt != "" {
		if !resourceID.MatchString(receipt) {
			return "", &provider.Failure{Kind: provider.InvalidResponse}
		}
		if c.name == provider.AlibabaECS {
			var status provider.ActionResult
			if change.Product == "alibaba-alb" {
				status, err = c.alibabaALBJob(ctx, scope.Region, change.ListenerID, receipt, "listener", "UpdateListenerAttribute")
			} else {
				status, err = c.alibabaNLBJob(ctx, scope.Region, receipt)
			}
			if err != nil || status != provider.ActionSucceeded {
				return status, err
			}
		}
	}
	if ready && policy == change.Policy {
		if c.name == provider.TencentCVM && change.Policy != "" {
			settings, err := c.readTencentCLBTLSSettings(ctx, scope.Region, policy)
			if provider.IsFailure(err, provider.PreconditionFailed) || (err == nil && settings != change.TencentTLS) {
				return provider.ActionFailed, nil
			}
			if err != nil {
				return "", err
			}
		}
		return provider.ActionSucceeded, nil
	}
	if ready && policy != change.CurrentPolicy {
		return provider.ActionFailed, nil
	}
	return provider.ActionPending, nil
}

func (c *Client) readLoadBalancerTLSPolicy(ctx context.Context, scope provider.Scope, change provider.LoadBalancerTLSPolicyChange) (string, bool, error) {
	if scope.Provider != c.name || scope.RemoteIdentity != c.identity {
		return "", false, &provider.Failure{Kind: provider.Unauthorized}
	}
	if scope.Kind != provider.LoadBalancer || !change.ValidFor(c.name) || !slices.Contains(c.profile.Regions, scope.Region) {
		return "", false, &provider.Failure{Kind: provider.Unsupported}
	}
	if c.name == provider.HuaweiECS {
		return c.readHuaweiListenerPolicy(ctx, scope.Region, change)
	}
	if c.name == provider.TencentCVM {
		return c.readTencentCLBTLSBinding(ctx, scope.Region, change.ID)
	}
	return c.readAlibabaListenerPolicy(ctx, scope.Region, change)
}

func (c *Client) readAlibabaListenerPolicy(ctx context.Context, region string, change provider.LoadBalancerTLSPolicyChange) (string, bool, error) {
	product := alibabaLBProduct(strings.TrimPrefix(change.Product, "alibaba-"))
	if !validLaunchID(change.ID, string(product)+"-") || !validAlibabaLoadBalancerListenerID(product, change.ListenerID) {
		return "", false, &provider.Failure{Kind: provider.Unsupported}
	}
	host, version := alibabaModernLBEndpoint(region, product)
	query := url.Values{"ListenerId": {change.ListenerID}}
	if product == alibabaNLB {
		query.Set("RegionId", region)
	}
	var item struct {
		Code, ListenerId, LoadBalancerId, RegionId, ListenerProtocol, ListenerStatus, SecurityPolicyId string
	}
	if err := c.alibaba(ctx, host, "GetListenerAttribute", version, query, &item); err != nil {
		return "", false, err
	}
	if item.Code != "" {
		return "", false, c.codeFailure(item.Code)
	}
	if item.LoadBalancerId != change.ID || item.ListenerId != change.ListenerID ||
		(product == alibabaNLB && item.RegionId != region) || (item.RegionId != "" && item.RegionId != region) ||
		!change.MatchesProtocol(item.ListenerProtocol) || item.ListenerStatus == "" || !provider.ValidLoadBalancerPolicyID(item.SecurityPolicyId) {
		return "", false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return item.SecurityPolicyId, item.ListenerStatus == "Running" || item.ListenerStatus == "Stopped", nil
}

func (c *Client) writeAlibabaListenerPolicy(ctx context.Context, region string, change provider.LoadBalancerTLSPolicyChange) (string, error) {
	product := alibabaLBProduct(strings.TrimPrefix(change.Product, "alibaba-"))
	host, version := alibabaModernLBEndpoint(region, product)
	query := url.Values{"ListenerId": {change.ListenerID}, "SecurityPolicyId": {change.Policy}}
	call := c.alibaba
	if product == alibabaNLB {
		query.Set("RegionId", region)
		call = c.alibabaForm
	}
	var result struct{ Code, JobId string }
	if err := call(ctx, host, "UpdateListenerAttribute", version, query, &result); err != nil {
		return "", err
	}
	if result.Code != "" {
		return "", c.codeFailure(result.Code)
	}
	return loadBalancerRenameReceipt(result.JobId)
}
