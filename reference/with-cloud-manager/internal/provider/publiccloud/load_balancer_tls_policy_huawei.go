package publiccloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"with-cloud-manager/internal/provider"
)

func (c *Client) readHuaweiListenerPolicy(ctx context.Context, region string, change provider.LoadBalancerTLSPolicyChange) (string, bool, error) {
	var result struct {
		LoadBalancer huaweiLoadBalancer `json:"loadbalancer"`
	}
	endpoint := c.huaweiELBEndpoint(region, "/loadbalancers/"+change.ID)
	if err := c.readHuawei(ctx, endpoint, &result); err != nil {
		return "", false, err
	}
	parent := result.LoadBalancer
	if parent.ID != change.ID || parent.Project != c.profile.ProjectID || parent.State == "" {
		return "", false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if !parent.Guaranteed {
		return "", false, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if !loadBalancerReady(change.Product, parent.State) {
		return "", false, nil
	}
	listener, err := c.huaweiListenerRequest(ctx, region, http.MethodGet, change.ID, change.ListenerID, nil)
	if err != nil {
		return "", false, err
	}
	policy, err := checkedHuaweiListenerPolicy(listener.Listener.huaweiELBListener, change)
	return policy, err == nil, err
}

func (c *Client) checkHuaweiListenerPolicyTarget(ctx context.Context, region, id string) error {
	var result struct {
		Policy struct {
			ID      string `json:"id"`
			Project string `json:"project_id"`
		} `json:"security_policy"`
	}
	err := c.readHuawei(ctx, c.huaweiELBEndpoint(region, "/security-policies/"+id), &result)
	if provider.IsFailure(err, provider.Absent) {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err != nil {
		return err
	}
	if result.Policy.ID != id || result.Policy.Project != c.profile.ProjectID {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	return nil
}

func (c *Client) huaweiELBEndpoint(region, path string) url.URL {
	return url.URL{Scheme: "https", Host: "elb." + region + ".myhuaweicloud.com", Path: "/v3/" + c.profile.ProjectID + "/elb" + path}
}

func checkedHuaweiListenerPolicy(listener huaweiELBListener, change provider.LoadBalancerTLSPolicyChange) (string, error) {
	policy := listener.effectiveTLSPolicy()
	validPolicy := huaweiResourceID.MatchString(listener.CustomPolicy)
	if listener.CustomPolicy == "" {
		validPolicy = provider.HuaweiBuiltinLoadBalancerPolicy(policy)
	}
	if !change.MatchesProtocol(listener.Protocol) || !validPolicy {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return policy, nil
}

func (c *Client) writeHuaweiListenerPolicy(ctx context.Context, region string, change provider.LoadBalancerTLSPolicyChange) (string, error) {
	type listenerPolicy struct {
		CustomPolicy *string `json:"security_policy_id"`
		Preset       string  `json:"tls_ciphers_policy,omitempty"`
	}
	update := listenerPolicy{CustomPolicy: &change.Policy}
	if provider.HuaweiBuiltinLoadBalancerPolicy(change.Policy) {
		// 恢复预置策略时，华为云要求显式清除自定义策略引用。
		update = listenerPolicy{Preset: change.Policy}
	}
	body, err := json.Marshal(struct {
		Listener listenerPolicy `json:"listener"`
	}{update})
	if err != nil {
		return "", err
	}
	result, err := c.huaweiListenerRequest(ctx, region, http.MethodPut, change.ID, change.ListenerID, body)
	if err != nil {
		return "", err
	}
	policy, err := checkedHuaweiListenerPolicy(result.Listener.huaweiELBListener, change)
	if err != nil || policy != change.Policy {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return loadBalancerRenameReceipt(result.RequestID)
}
