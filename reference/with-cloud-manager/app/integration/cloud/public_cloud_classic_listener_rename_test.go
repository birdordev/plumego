package cloudtest

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceAlibabaClassicListenerRename(t *testing.T) {
	for _, protocol := range []string{"TCP", "UDP", "HTTP", "HTTPS"} {
		t.Run(protocol, func(t *testing.T) {
			t.Parallel()
			const id = "lb-fixture"
			f := &loadBalancerRenameFixture{classicProtocol: protocol, loadBalancerConfigurationFixture: loadBalancerConfigurationFixture{
				vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou"},
				product:            "alibaba-clb", id: id, listener: id + "." + strings.ToLower(protocol) + ".443",
			}}
			testLoadBalancerRename(t, f)
		})
	}
}

func (f *loadBalancerRenameFixture) alibabaClassicListenerRename(t *testing.T, w http.ResponseWriter, action string, q url.Values) bool {
	t.Helper()
	if q.Get("LoadBalancerId") != f.id || q.Get("ListenerPort") != "443" {
		return false
	}
	switch action {
	case "DescribeLoadBalancer" + f.classicProtocol + "ListenerAttribute":
		if len(q) != 3 {
			return false
		}
		status := "running"
		if f.classicProtocol == "UDP" {
			status = "stopped"
		}
		if !f.settled.Load() {
			status = "starting"
		}
		result := map[string]any{"LoadBalancerId": f.id, "ListenerPort": 443, "Status": status, "Description": f.name.Load()}
		if f.wrongTarget.Load() {
			switch f.classicProtocol {
			case "TCP":
				result["LoadBalancerId"] = "lb-unrelated"
			case "UDP":
				result["ListenerPort"] = 444
			case "HTTP":
				result["RegionId"] = "cn-shanghai"
			case "HTTPS":
				delete(result, "Description")
			}
		}
		return sendNetworkFixture(t, w, result)
	case "SetLoadBalancer" + f.classicProtocol + "ListenerAttribute":
		if len(q) != 4 {
			return false
		}
		return f.acceptRename(t, w, f.id, q.Get("Description"), func() bool {
			return sendNetworkFixture(t, w, map[string]any{"RequestId": fixtureLoadBalancerReceipt})
		})
	default:
		return false
	}
}
