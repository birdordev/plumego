package publiccloud

import (
	"context"
	"net/netip"

	"with-cloud-manager/internal/provider"
)

func (c *Client) resolveAlibabaClassicBackendAttachment(ctx context.Context, scope provider.Scope, target provider.LoadBalancerBackendAttach) (backendAttachmentEndpoint, bool, error) {
	if scope.Kind != provider.LoadBalancer {
		return backendAttachmentEndpoint{}, false, &provider.Failure{Kind: provider.Unsupported}
	}
	parent, err := c.observeLoadBalancer(ctx, scope, target.ParentID)
	if err != nil {
		return backendAttachmentEndpoint{}, false, err
	}
	network := matchingBackendNetwork(parent, "")
	if parent.LoadBalancer.Product != target.Product || network == "" {
		return backendAttachmentEndpoint{}, false, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	endpoint, err := c.readAlibabaBackendEndpoint(ctx, scope.Region, target.InstanceID, network)
	endpoint.network = network
	return endpoint, loadBalancerReady(target.Product, parent.Status), err
}

func (c *Client) observeAlibabaClassicBackendAttachment(ctx context.Context, region string, target provider.LoadBalancerBackendAttach,
	endpoint backendAttachmentEndpoint, record func(string, string, *int, bool) error) error {
	group, err := c.describeAlibabaClassicTargetGroup(ctx, region, target.ParentID, target.GroupID)
	if err != nil {
		return err
	}
	rows := group.BackendServers.BackendServer
	if rows == nil {
		return invalidLoadBalancerBackend()
	}
	for _, row := range rows {
		selector, ok := row.selector()
		if !ok {
			return invalidLoadBalancerBackend()
		}
		if row.Port != target.Port {
			continue
		}
		var address netip.Addr
		if row.ServerIp != "" {
			address, err = netip.ParseAddr(row.ServerIp)
			if err != nil || address.Zone() != "" {
				return invalidLoadBalancerBackend()
			}
			address = address.Unmap()
		}
		if selector.ServerID != target.InstanceID && address != endpoint.address {
			continue
		}
		if selector.ServerID != target.InstanceID || selector.Type != "ecs" || (address.IsValid() && address != endpoint.address) {
			return invalidLoadBalancerBackend()
		}
		if err := record(row.ServerId, row.ServerIp, row.Weight, true); err != nil {
			return err
		}
	}
	return nil
}
