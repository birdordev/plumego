package commands

import (
	"encoding/json"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func fixtureRedfishProcessorSpec() *redfishProcessorPreflightSpec {
	return &redfishProcessorPreflightSpec{Systems: []redfishProcessorSystemSpec{
		{UUID: fixtureRedfishSystemOne, ExpectedInstalled: 1},
		{UUID: fixtureRedfishSystemTwo, ExpectedInstalled: 1, MaximumWarning: 1, RequireFaultSockets: true},
	}}
}

func TestAcceptanceRedfishProcessorPreflight(t *testing.T) {
	t.Parallel()
	const unverified = "redfish_processor_coverage_unverified"
	for _, tc := range []struct {
		name, mode, issue string
		budget, requests  int
		edit              func(*cloudPreflightCase)
	}{
		{name: "批准的两台设备", mode: "session processors", budget: 11, requests: 11},
		{name: "与内存一起采证", mode: "session processors and memory", budget: 15, requests: 15,
			edit: func(c *cloudPreflightCase) { c.RedfishMemory = fixtureRedfishMemorySpec() }},
		{name: "GPU 不占 CPU 故障额度", mode: "session processors gpu", budget: 12, requests: 12},
		{name: "缺少整机汇总时仍按批准数量验收", mode: "session processors without summary count", budget: 11, requests: 11},
		{name: "整机汇总矛盾", mode: "session processors summary mismatch", budget: 11, requests: 11, issue: unverified},
		{name: "CPU 数量不符", mode: "session processors", budget: 11, requests: 11, issue: unverified,
			edit: func(c *cloudPreflightCase) { c.RedfishProcessors.Systems[0].ExpectedInstalled = 2 }},
		{name: "超过警告门槛", mode: "session processors", budget: 11, requests: 11, issue: unverified,
			edit: func(c *cloudPreflightCase) { c.RedfishProcessors.Systems[1].MaximumWarning = 0 }},
		{name: "超过严重故障门槛", mode: "session processors critical", budget: 11, requests: 11, issue: unverified},
		{name: "明确允许已定位的严重故障", mode: "session processors critical", budget: 11, requests: 11,
			edit: func(c *cloudPreflightCase) {
				c.RedfishProcessors.Systems[1].MaximumWarning, c.RedfishProcessors.Systems[1].MaximumCritical = 0, 1
			}},
		{name: "缺少要求的故障插槽", mode: "session processors missing socket", budget: 11, requests: 11, issue: unverified},
		{name: "缺少健康状态", mode: "session processors unknown health", budget: 11, requests: 11, issue: unverified},
		{name: "缺少类型", mode: "session processors unknown type", budget: 11, requests: 11, issue: unverified},
		{name: "缺少处理器清单", mode: "session processors unreported", budget: 11, requests: 9, issue: unverified},
		{name: "设备换机", mode: "session processors", budget: 11, requests: 11, issue: unverified,
			edit: func(c *cloudPreflightCase) { c.RedfishProcessors.Systems[1].UUID = fixtureRedfishUUID }},
		{name: "出现未批准设备", mode: "session processors", budget: 11, requests: 11, issue: unverified,
			edit: func(c *cloudPreflightCase) {
				c.MinimumObjects = new(1)
				c.RedfishProcessors.Systems = c.RedfishProcessors.Systems[:1]
			}},
		{name: "请求预算保留会话注销", mode: "session processors", budget: 10, requests: 10, issue: "request_budget_exhausted"},
		{name: "配置未启用采集", budget: 11, issue: "redfish_processor_inventory_disabled"},
		{name: "常规预检只请求批准的资源", mode: "session processors", budget: 7, requests: 7,
			edit: func(c *cloudPreflightCase) { c.RedfishProcessors = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bmc, entry, path := newSitePreflightFixture(t, provider.Redfish, tc.mode)
			entry.RedfishProcessors, entry.MaxRequests = fixtureRedfishProcessorSpec(), tc.budget
			if tc.edit != nil {
				tc.edit(&entry)
			}
			result := checkCloudPreflight(t.Context(), readPreflightProfile(path, entry), entry, nil)
			completed := tc.requests != 0 && tc.issue != "request_budget_exhausted"
			if result.Passed != (tc.issue == "") || result.Issue != tc.issue || result.Completed != completed ||
				result.Requests != tc.requests || int(bmc.requests.Load()) != tc.requests ||
				(result.RedfishProcessors != nil) != (completed && entry.RedfishProcessors != nil) {
				t.Fatalf("处理器采证结果异常：%+v，请求 %d", result, bmc.requests.Load())
			}
			if tc.requests != 0 && (bmc.logins.Load() != 1 || bmc.logouts.Load() != 1) {
				t.Fatal("处理器采证未保留会话注销额度")
			}
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{fixtureRedfishSystemOne, fixtureRedfishSystemTwo, "private-processor-serial", "private CPU socket",
				"private-node-one", fixtureSessionToken, "/redfish/v1/"} {
				if strings.Contains(string(body), private) {
					t.Fatal("处理器报告保留了 BMC 原始标识、路径或令牌")
				}
			}
		})
	}
}

func TestRedfishProcessorPreflightManifest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*cloudPreflightManifest)
		valid bool
	}{
		{name: "批准清单", valid: true},
		{name: "两个故障门槛独立设置", valid: true, edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishProcessors.Systems[1].MaximumCritical = 1 }},
		{name: "旧版本", edit: func(m *cloudPreflightManifest) { m.Version, m.Tenant, m.Project, m.Cases[0].Account = 2, "", "", "" }},
		{name: "重复设备", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishProcessors.Systems[1].UUID = fixtureRedfishSystemOne
		}},
		{name: "无效设备标识", edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishProcessors.Systems[1].UUID = "server2" }},
		{name: "未提供 CPU 数量", edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishProcessors.Systems[1].ExpectedInstalled = 0 }},
		{name: "CPU 数量超限", edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishProcessors.Systems[1].ExpectedInstalled = 257 }},
		{name: "负数故障门槛", edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishProcessors.Systems[1].MaximumCritical = -1 }},
		{name: "故障门槛超过 CPU 总数", edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishProcessors.Systems[1].MaximumCritical = 2 }},
		{name: "请求额度超限", edit: func(m *cloudPreflightManifest) { m.Cases[0].MaxRequests = 4097 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := cloudPreflightCase{Name: "rack", Provider: provider.Redfish, Account: "rack", CredentialRef: "fixture/rack",
				ExpectedIdentity: "redfish:" + fixtureRedfishUUID + ":rack", Region: "rack", Kind: provider.BareMetal,
				MinimumObjects: new(2), MaxRequests: 512, RedfishProcessors: fixtureRedfishProcessorSpec()}
			manifest := cloudPreflightManifest{Version: 3, Tenant: "lab", Project: "compute", Cases: []cloudPreflightCase{entry}}
			if tc.edit != nil {
				tc.edit(&manifest)
			}
			_, err := readCloudPreflightManifest(marshalReleasePreflightFixture(t, manifest))
			if (err == nil) != tc.valid {
				t.Fatalf("处理器批准清单校验结果异常：%v", err)
			}
		})
	}
}
