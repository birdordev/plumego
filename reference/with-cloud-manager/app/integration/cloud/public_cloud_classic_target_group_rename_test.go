package cloudtest

import (
	"net/http"
	"net/url"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceAlibabaClassicTargetGroupRename(t *testing.T) {
	f := &loadBalancerRenameFixture{loadBalancerConfigurationFixture: loadBalancerConfigurationFixture{
		vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou"},
		product:            "alibaba-clb", id: "lb-fixture", group: "rsp-fixture",
	}}
	testLoadBalancerRename(t, f)
}

func (f *loadBalancerRenameFixture) alibabaClassicTargetGroupRename(t *testing.T, w http.ResponseWriter, action string, q url.Values) bool {
	t.Helper()
	if q.Get("VServerGroupId") != f.group {
		return false
	}
	switch action {
	case "DescribeVServerGroupAttribute":
		if len(q) != 2 {
			return false
		}
		parent := f.id
		if f.wrongTarget.Load() {
			parent = "lb-unrelated"
		}
		name := f.name.Load()
		if !f.settled.Load() {
			name = f.previousName.Load()
		}
		return sendNetworkFixture(t, w, map[string]any{"LoadBalancerId": parent, "VServerGroupId": f.group, "VServerGroupName": name})
	case "SetVServerGroupAttribute":
		if len(q) != 3 {
			return false
		}
		name := q.Get("VServerGroupName")
		return f.acceptRename(t, w, f.id, name, func() bool {
			return sendNetworkFixture(t, w, map[string]any{"RequestId": fixtureLoadBalancerReceipt, "VServerGroupId": f.group, "VServerGroupName": name})
		})
	default:
		return false
	}
}
