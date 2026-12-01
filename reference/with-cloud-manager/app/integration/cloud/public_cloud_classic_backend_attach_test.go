package cloudtest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceAlibabaClassicBackendAttach(t *testing.T) {
	f := &backendWeightFixture{
		loadBalancerRenameFixture: loadBalancerRenameFixture{loadBalancerConfigurationFixture: loadBalancerConfigurationFixture{
			vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou"},
			product:            "alibaba-clb", id: "lb-fixture", group: "rsp-fixture",
		}},
		member: "i-attachment", other: "i-sibling",
	}
	testLoadBalancerBackendAttach(t, &backendAttachFixture{backendWeightFixture: f})
}

func (f *backendAttachFixture) alibabaClassicAttach(t *testing.T, w http.ResponseWriter, r *http.Request, action string) bool {
	t.Helper()
	q := r.URL.Query()
	if r.Method != http.MethodPost || r.Host != "slb.aliyuncs.com" || r.Header.Get("X-ACS-Version") != "2014-05-15" ||
		r.Header.Get("X-ACS-Security-Token") != fixtureLaunchSession || !validFixtureAlibabaSignature(r, fixtureLaunchKey, fixtureLaunchSecret) ||
		q.Get("RegionId") != f.region {
		return false
	}
	if action == "DescribeLoadBalancers" {
		if q.Get("LoadBalancerId") != f.id || q.Get("PageNumber") != "1" || q.Get("PageSize") != "50" || len(q) != 4 {
			return false
		}
		return sendNetworkFixture(t, w, map[string]any{"TotalCount": 1, "PageSize": 50, "PageNumber": 1,
			"LoadBalancers": map[string]any{"LoadBalancer": []map[string]any{{
				"RegionId": f.region, "LoadBalancerId": f.id, "LoadBalancerStatus": "active",
				"VpcId": "vpc-fixture", "AddressType": "intranet", "Address": "10.20.1.1",
			}}}})
	}
	var input []map[string]string
	if len(q) != 3 || q.Get("VServerGroupId") != f.group || json.Unmarshal([]byte(q.Get("BackendServers")), &input) != nil || len(input) != 1 {
		return false
	}
	member := input[0]
	if len(member) != 4 || member["ServerId"] != f.member || member["Type"] != "ecs" ||
		member["Port"] != strconv.Itoa(weightEndpointPort) || member["Weight"] != "0" {
		return false
	}
	return f.recordAttach(t, w, func() bool {
		return sendNetworkFixture(t, w, map[string]any{"VServerGroupId": f.group, "RequestId": fixtureLoadBalancerReceipt})
	})
}
