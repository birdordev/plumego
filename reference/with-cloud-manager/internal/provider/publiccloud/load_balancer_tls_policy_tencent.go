package publiccloud

import (
	"context"
	"encoding/json"

	"with-cloud-manager/internal/provider"
)

func (c *Client) readTencentCLBTLSBinding(ctx context.Context, region, id string) (string, bool, error) {
	rows, next, err := c.tencentLoadBalancerRows(ctx, region, "", id)
	if err != nil {
		return "", false, err
	}
	if next != "" || len(rows) > 1 {
		return "", false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if len(rows) == 0 {
		return "", false, &provider.Failure{Kind: provider.Absent}
	}
	row := rows[0]
	if row.LoadBalancerId != id || row.Forward == nil || row.Status == nil {
		return "", false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if *row.Forward != 1 || row.ConfigId == nil || (*row.ConfigId != "" && !provider.ValidTencentCLBTLSConfigID(*row.ConfigId)) {
		return "", false, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return *row.ConfigId, *row.Status == 1, nil
}

func (c *Client) checkTencentCLBTLSPreflight(ctx context.Context, region string, change provider.LoadBalancerTLSPolicyChange) error {
	body, err := json.Marshal(struct{ LoadBalancerId, Protocol string }{change.ID, "HTTPS"})
	if err != nil {
		return err
	}
	var result struct {
		TotalCount *int
		Listeners  []struct{ ListenerId, Protocol string }
	}
	if err := c.tencent(ctx, "clb", region, "DescribeListeners", "2018-03-17", body, &result); err != nil {
		return err
	}
	if result.TotalCount == nil || result.Listeners == nil || *result.TotalCount != len(result.Listeners) || len(result.Listeners) > provider.MaxLoadBalancerComponents {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	if len(result.Listeners) == 0 {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	for _, item := range result.Listeners {
		if !validLaunchID(item.ListenerId, "lbl-") || item.Protocol != "HTTPS" {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
	}
	configID, _ := tencentCLBTLSBindingArgs(change)
	settings, err := c.readTencentCLBTLSSettings(ctx, region, configID)
	if err != nil {
		return err
	}
	if settings != change.TencentTLS {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}

func (c *Client) readTencentCLBTLSSettings(ctx context.Context, region, configID string) (provider.TencentCLBTLSSettings, error) {
	body, err := json.Marshal(struct {
		ConfigType string
		UconfigIds []string
		Limit      int
	}{"CLB", []string{configID}, 2})
	if err != nil {
		return provider.TencentCLBTLSSettings{}, err
	}
	var result struct {
		TotalCount *int
		ConfigList []struct{ UconfigId, ConfigType, ConfigContent string }
	}
	if err := c.tencent(ctx, "clb", region, "DescribeCustomizedConfigList", "2018-03-17", body, &result); err != nil {
		return provider.TencentCLBTLSSettings{}, err
	}
	if result.TotalCount == nil || *result.TotalCount != len(result.ConfigList) || len(result.ConfigList) > 1 {
		return provider.TencentCLBTLSSettings{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if len(result.ConfigList) == 0 {
		return provider.TencentCLBTLSSettings{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	row := result.ConfigList[0]
	if row.UconfigId != configID || row.ConfigType != "CLB" {
		return provider.TencentCLBTLSSettings{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	settings, ok := provider.ParseTencentCLBTLS(row.ConfigContent)
	if !ok {
		return provider.TencentCLBTLSSettings{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return settings, nil
}

func (c *Client) writeTencentCLBTLSBinding(ctx context.Context, region string, change provider.LoadBalancerTLSPolicyChange) (string, error) {
	configID, operation := tencentCLBTLSBindingArgs(change)
	body, err := json.Marshal(struct {
		UconfigId, OperationType string
		LoadBalancerIds          []string
	}{configID, operation, []string{change.ID}})
	if err != nil {
		return "", err
	}
	var result struct{ ConfigId, RequestId string }
	if err := c.tencent(ctx, "clb", region, "SetCustomizedConfigForLoadBalancer", "2018-03-17", body, &result); err != nil {
		return "", err
	}
	if result.ConfigId != configID {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return loadBalancerRenameReceipt(result.RequestId)
}

func tencentCLBTLSBindingArgs(change provider.LoadBalancerTLSPolicyChange) (configID, operation string) {
	if change.Policy == "" {
		return change.CurrentPolicy, "UNBIND"
	}
	return change.Policy, "BIND"
}
