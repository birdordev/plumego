package publiccloud

import (
	"context"
	"encoding/json"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"with-cloud-manager/internal/provider"
)

type alibabaClassicBackend struct {
	alibabaLBServer
	Type string
}

type alibabaClassicBackendSelector struct {
	ServerID string `json:"ServerId"`
	Type     string `json:"Type"`
	ServerIP string `json:"ServerIp,omitempty"`
	Port     string `json:"Port"`
}

func (row alibabaClassicBackend) selector() (alibabaClassicBackendSelector, bool) {
	if row.Port < 1 || row.Port > 65535 {
		return alibabaClassicBackendSelector{}, false
	}
	selector := alibabaClassicBackendSelector{ServerID: row.ServerId, Type: row.Type, Port: strconv.Itoa(row.Port)}
	switch row.Type {
	case "", "ecs":
		selector.Type = "ecs"
		return selector, validLaunchID(row.ServerId, "i-")
	case "eni", "eci":
		addr, err := netip.ParseAddr(row.ServerIp)
		if err != nil || addr.Zone() != "" || !validLaunchID(row.ServerId, row.Type+"-") {
			return alibabaClassicBackendSelector{}, false
		}
		selector.ServerIP = addr.Unmap().String()
		return selector, true
	default:
		return alibabaClassicBackendSelector{}, false
	}
}

func alibabaClassicBackendSelectors(rows []alibabaClassicBackend) map[alibabaClassicBackendSelector]int {
	counts := make(map[alibabaClassicBackendSelector]int, len(rows))
	for _, row := range rows {
		if selector, ok := row.selector(); ok {
			counts[selector]++
		}
	}
	return counts
}

func (selector alibabaClassicBackendSelector) bindingKey(reader *loadBalancerBackendRead) string {
	return reader.keyFor("alibaba-classic-binding\x00" + strings.Join([]string{selector.Type, selector.ServerID, selector.ServerIP, selector.Port}, "\x00"))
}

func (c *Client) readAlibabaClassicBackendMember(ctx context.Context, scope provider.Scope, target provider.LoadBalancerBackendTarget, bindingKey string) (backendMemberRead, error) {
	if scope.Provider != c.name || scope.RemoteIdentity != c.identity {
		return backendMemberRead{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	if scope.Kind != provider.LoadBalancer || !slices.Contains(c.profile.Regions, scope.Region) {
		return backendMemberRead{}, &provider.Failure{Kind: provider.Unsupported}
	}
	group, err := c.describeAlibabaClassicTargetGroup(ctx, scope.Region, target.ParentID, target.GroupID)
	if err != nil {
		return backendMemberRead{}, err
	}
	rows := group.BackendServers.BackendServer
	if rows == nil {
		return backendMemberRead{}, invalidLoadBalancerBackend()
	}
	reader := newLoadBalancerBackendRead(target.Secret)
	if bindingKey != "" {
		present := false
		for _, row := range rows {
			selector, ok := row.selector()
			if !ok {
				return backendMemberRead{}, invalidLoadBalancerBackend()
			}
			present = present || selector.bindingKey(reader) == bindingKey
		}
		return backendMemberRead{present: present, ready: true}, nil
	}
	counts := alibabaClassicBackendSelectors(rows)
	var found backendMemberRead
	for _, row := range rows {
		key, err := reader.endpointKey(row.ServerId, row.ServerIp, row.Port)
		if err != nil {
			return backendMemberRead{}, err
		}
		if key != target.MemberKey {
			continue
		}
		selector, ok := row.selector()
		if found.present || !ok || counts[selector] != 1 || row.Weight == nil || *row.Weight < 0 || *row.Weight > 100 {
			return backendMemberRead{}, invalidLoadBalancerBackend()
		}
		found = backendMemberRead{present: true, ready: true, weight: *row.Weight,
			bindingKey: selector.bindingKey(reader),
			setWeight: func(ctx context.Context, weight int) (string, error) {
				return c.writeRequestClient().writeAlibabaClassicBackendMember(ctx, scope.Region, target.GroupID, "SetVServerGroupAttribute", selector, strconv.Itoa(weight))
			},
			detach: func(ctx context.Context) (string, error) {
				return c.writeRequestClient().writeAlibabaClassicBackendMember(ctx, scope.Region, target.GroupID, "RemoveVServerGroupBackendServers", selector, "")
			}}
	}
	return found, nil
}

func (c *Client) writeAlibabaClassicBackendMember(ctx context.Context, region, groupID, action string, selector alibabaClassicBackendSelector, weight string) (string, error) {
	body, err := json.Marshal([]struct {
		alibabaClassicBackendSelector
		Weight string `json:",omitempty"`
	}{{selector, weight}})
	if err != nil {
		return "", err
	}
	query := url.Values{"RegionId": {region}, "VServerGroupId": {groupID}, "BackendServers": {string(body)}}
	var result struct{ Code, RequestId, VServerGroupId string }
	if err := c.alibaba(ctx, alibabaClassicLBEndpoint(region), action, "2014-05-15", query, &result); err != nil {
		return "", err
	}
	if result.Code != "" {
		return "", c.codeFailure(result.Code)
	}
	if result.VServerGroupId != groupID {
		return "", invalidLoadBalancerBackend()
	}
	return loadBalancerRenameReceipt(result.RequestId)
}
