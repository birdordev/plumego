package commands

import (
	"encoding/json"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func fixtureRedfishNetworkSpec() *redfishNetworkPreflightSpec {
	return &redfishNetworkPreflightSpec{Systems: []redfishNetworkSystemSpec{
		{UUID: fixtureRedfishSystemOne, ExpectedInterfaces: 1, MinimumLinkUp: 1, MinimumLinkUpSpeedMbps: 1000},
		{UUID: fixtureRedfishSystemTwo, ExpectedInterfaces: 2, MinimumLinkUp: 2, MinimumLinkUpSpeedMbps: 11000},
	}}
}

func TestAcceptanceRedfishNetworkPreflight(t *testing.T) {
	t.Parallel()
	const unverified = "redfish_network_coverage_unverified"
	oneLinkAllowed := func(c *cloudPreflightCase) {
		c.RedfishNetwork.Systems[1].MinimumLinkUp = 1
		c.RedfishNetwork.Systems[1].MinimumLinkUpSpeedMbps = 10000
	}
	for _, tc := range []struct {
		name, mode, issue string
		budget, requests  int
		edit              func(*cloudPreflightCase)
	}{
		{name: "两台设备满足链路和速率门槛", mode: "session network", budget: 12, requests: 12},
		{name: "与其他硬件专项一起采证", mode: "session processors and memory and storage and network", budget: 27, requests: 27,
			edit: func(c *cloudPreflightCase) {
				c.RedfishMemory, c.RedfishProcessors = fixtureRedfishMemorySpec(), fixtureRedfishProcessorSpec()
				c.RedfishStorage = fixtureRedfishStorageSpec()
			}},
		{name: "链路掉线", mode: "session network link down", budget: 12, requests: 12, issue: unverified},
		{name: "剩余活动链路满足批准门槛", mode: "session network link down", budget: 12, requests: 12, edit: oneLinkAllowed},
		{name: "已禁用接口不算活动链路", mode: "session network disabled", budget: 12, requests: 12, issue: unverified},
		{name: "已禁用接口计入在位接口", mode: "session network disabled", budget: 12, requests: 12, edit: oneLinkAllowed},
		{name: "未知链路状态", mode: "session network unknown link", budget: 12, requests: 12, issue: unverified, edit: oneLinkAllowed},
		{name: "活动接口缺少速率", mode: "session network no speed", budget: 12, requests: 12, issue: unverified, edit: oneLinkAllowed},
		{name: "活动链路速率合计不足", mode: "session network", budget: 12, requests: 12, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishNetwork.Systems[1].MinimumLinkUpSpeedMbps++
		}},
		{name: "缺少接口集合", mode: "session network unreported", budget: 12, requests: 9, issue: unverified},
		{name: "空槽不计入在位接口", mode: "session network absent interface", budget: 12, requests: 12, edit: func(c *cloudPreflightCase) {
			oneLinkAllowed(c)
			c.RedfishNetwork.Systems[1].ExpectedInterfaces = 1
		}},
		{name: "设备替换", mode: "session network", budget: 12, requests: 12, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishNetwork.Systems[1].UUID = fixtureRedfishUUID
		}},
		{name: "发现额外设备", mode: "session network", budget: 12, requests: 12, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishNetwork.Systems, c.MinimumObjects = c.RedfishNetwork.Systems[:1], new(1)
		}},
		{name: "预留注销预算", mode: "session network", budget: 11, requests: 11, issue: "request_budget_exhausted"},
		{name: "站点配置未打开采集", budget: 12, issue: "redfish_network_inventory_disabled"},
		{name: "常规预检沿用配置但省略专项证据", mode: "session network", budget: 12, requests: 12, edit: func(c *cloudPreflightCase) {
			c.RedfishNetwork = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bmc, entry, path := newSitePreflightFixture(t, provider.Redfish, tc.mode)
			entry.RedfishNetwork, entry.MaxRequests = fixtureRedfishNetworkSpec(), tc.budget
			if tc.edit != nil {
				tc.edit(&entry)
			}
			result := checkCloudPreflight(t.Context(), readPreflightProfile(path, entry), entry, nil)
			completed := tc.requests != 0 && tc.issue != "request_budget_exhausted"
			if result.Passed != (tc.issue == "") || result.Issue != tc.issue || result.Completed != completed ||
				result.Requests != tc.requests || int(bmc.requests.Load()) != tc.requests ||
				(result.RedfishNetwork != nil) != (completed && entry.RedfishNetwork != nil) {
				t.Fatalf("主机链路预检结果不符，结果=%+v，请求数=%d", result, bmc.requests.Load())
			}
			if tc.requests != 0 && (bmc.logins.Load() != 1 || bmc.logouts.Load() != 1) {
				t.Fatal("主机链路预检未保留会话注销额度")
			}
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{fixtureRedfishSystemOne, fixtureRedfishSystemTwo, fixtureSessionToken,
				"02:30:40:50:60:70", "192.0.2.91", "VLANId", "/redfish/v1/"} {
				if strings.Contains(string(body), private) {
					t.Fatal("链路证据包含原始设备标识、网络地址、VLAN、路径或令牌")
				}
			}
		})
	}
}

func TestRedfishNetworkPreflightManifest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*cloudPreflightManifest)
		valid bool
	}{
		{name: "批准清单", valid: true},
		{name: "旧版本", edit: func(m *cloudPreflightManifest) { m.Version, m.Tenant, m.Project, m.Cases[0].Account = 2, "", "", "" }},
		{name: "设备重复", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishNetwork.Systems[1].UUID = fixtureRedfishSystemOne
		}},
		{name: "接口数超限", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishNetwork.Systems[0].ExpectedInterfaces = provider.MaxBareMetalNetworkInterfaces + 1
		}},
		{name: "活动链路下限为零", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishNetwork.Systems[0].MinimumLinkUp = 0
		}},
		{name: "活动链路下限超过批准接口数", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishNetwork.Systems[0].MinimumLinkUp = 2
		}},
		{name: "缺少速率门槛", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishNetwork.Systems[0].MinimumLinkUpSpeedMbps = 0
		}},
		{name: "最低设备数超过批准清单", edit: func(m *cloudPreflightManifest) { m.Cases[0].MinimumObjects = new(3) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := cloudPreflightCase{Name: "rack", Provider: provider.Redfish, Account: "rack", CredentialRef: "fixture/rack",
				ExpectedIdentity: "redfish:" + fixtureRedfishUUID + ":rack", Region: "rack", Kind: provider.BareMetal,
				MinimumObjects: new(2), MaxRequests: 4096, RedfishNetwork: fixtureRedfishNetworkSpec()}
			manifest := cloudPreflightManifest{Version: 3, Tenant: "lab", Project: "compute", Cases: []cloudPreflightCase{entry}}
			if tc.edit != nil {
				tc.edit(&manifest)
			}
			parsed, err := readCloudPreflightManifest(marshalReleasePreflightFixture(t, manifest))
			if (err == nil) != tc.valid || tc.valid && !parsed.Cases[0].requiresAccountOwnership() {
				t.Fatalf("链路批准清单或归属策略不符：%v", err)
			}
		})
	}
}
