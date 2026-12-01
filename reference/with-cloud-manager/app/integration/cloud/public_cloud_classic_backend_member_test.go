package cloudtest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceAlibabaClassicBackendWeight(t *testing.T) {
	alibabaClassicBackendFixtures(t, testLoadBalancerBackendWeight)
}

func TestAcceptanceAlibabaClassicBackendDetach(t *testing.T) {
	alibabaClassicBackendFixtures(t, testLoadBalancerBackendDetach)
}

func alibabaClassicBackendFixtures(t *testing.T, run func(*testing.T, *backendWeightFixture)) {
	t.Helper()
	for _, member := range []string{"i-weight", "eni-weight", "eci-weight"} {
		t.Run(member, func(t *testing.T) {
			t.Parallel()
			f := &backendWeightFixture{
				loadBalancerRenameFixture: loadBalancerRenameFixture{loadBalancerConfigurationFixture: loadBalancerConfigurationFixture{
					vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou"},
					product:            "alibaba-clb", id: "lb-fixture", group: "rsp-fixture",
				}},
				member: member, other: "i-sibling",
			}
			if member == "eni-weight" {
				f.other = member
			}
			run(t, f)
		})
	}
}

func (f *backendWeightFixture) alibabaClassicMember(t *testing.T, w http.ResponseWriter, r *http.Request, action string) bool {
	t.Helper()
	q := r.URL.Query()
	if r.Method != http.MethodPost || r.Host != "slb.aliyuncs.com" || r.Header.Get("X-ACS-Version") != "2014-05-15" ||
		r.Header.Get("X-ACS-Security-Token") != fixtureLaunchSession || !validFixtureAlibabaSignature(r, fixtureLaunchKey, fixtureLaunchSecret) ||
		q.Get("RegionId") != f.region || q.Get("VServerGroupId") != f.group {
		return false
	}
	kind, _, _ := strings.Cut(f.member, "-")
	if kind == "i" {
		kind = "ecs"
	}
	if action != "DescribeVServerGroupAttribute" {
		var input []map[string]string
		if len(q) != 3 || json.Unmarshal([]byte(q.Get("BackendServers")), &input) != nil || len(input) != 1 {
			return false
		}
		member := input[0]
		if member["ServerId"] != f.member || member["Type"] != kind || member["Port"] != strconv.Itoa(weightEndpointPort) {
			return false
		}
		fields := 3
		if kind != "ecs" {
			fields++
			if member["ServerIp"] != weightEndpointMember {
				return false
			}
		}
		if action == "SetVServerGroupAttribute" {
			fields++
		}
		if len(member) != fields || (kind == "ecs" && member["ServerIp"] != "") {
			return false
		}
		receipt := func() bool {
			return sendNetworkFixture(t, w, map[string]any{"VServerGroupId": f.group, "RequestId": fixtureLoadBalancerReceipt})
		}
		if action == "RemoveVServerGroupBackendServers" {
			return f.applyDetach(t, w, receipt)
		}
		weight, err := strconv.Atoi(member["Weight"])
		if err != nil {
			return false
		}
		return f.applyWeight(t, w, weight, receipt)
	}
	if len(q) != 2 {
		return false
	}
	parent := f.id
	if f.wrongTarget.Load() {
		parent = "lb-other"
	}
	weight := f.weight.Load()
	if !f.removing.Load() && !f.settled.Load() {
		if f.dropReply.Load() {
			weight = 0
		} else {
			weight = 20
		}
	}
	member := map[string]any{"ServerId": f.member, "ServerIp": weightEndpointMember, "Type": kind, "Port": weightEndpointPort, "Weight": weight}
	otherType := "ecs"
	if f.member == f.other {
		otherType = kind
	}
	rows := []map[string]any{{"ServerId": f.other, "Type": otherType, "ServerIp": weightEndpointSibling, "Weight": 100, "Port": weightEndpointPort}}
	if !f.removed.Load() {
		if f.removing.Load() && f.changedMemberAttributes.Load() {
			if kind == "ecs" {
				member["ServerIp"] = "10.20.0.9"
			} else {
				member["ServerIp"] = "::ffff:" + weightEndpointMember
			}
			delete(member, "Weight")
		}
		rows = append(rows, member)
	}
	if !f.removing.Load() && f.changedMemberAttributes.Load() {
		if kind == "ecs" {
			rows = append(rows, map[string]any{"ServerId": f.member, "ServerIp": "10.20.0.9", "Type": kind, "Port": weightEndpointPort, "Weight": weight})
		} else {
			rows = append(rows, member)
		}
	}
	return sendNetworkFixture(t, w, map[string]any{"LoadBalancerId": parent, "VServerGroupId": f.group,
		"BackendServers": map[string]any{"BackendServer": rows}})
}
