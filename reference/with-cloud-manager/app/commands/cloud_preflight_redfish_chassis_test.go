package commands

import (
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceRedfishChassisPreflight(t *testing.T) {
	for _, tc := range []struct {
		name, mode, issue                 string
		budget, requests, complete, meets int
		minimumSupplies                   int
	}{
		{name: "完整且有健康告警", mode: "session chassis", budget: 11, requests: 11, complete: 1, meets: 1},
		{name: "硬件数量不足", mode: "session chassis", budget: 11, requests: 11, complete: 1, minimumSupplies: 2,
			issue: "minimum_redfish_chassis_coverage_not_met"},
		{name: "健康读数未知", mode: "session chassis unknown power", budget: 11, requests: 11,
			issue: "minimum_redfish_chassis_coverage_not_met"},
		{name: "缺少电源模块清单", mode: "session chassis missing power", budget: 11, requests: 10,
			issue: "minimum_redfish_chassis_coverage_not_met"},
		{name: "保留会话注销额度", mode: "session chassis", budget: 10, requests: 10, issue: "request_budget_exhausted"},
		{name: "配置未启用机箱采集", mode: "", budget: 11, issue: "redfish_chassis_inventory_disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bmc, entry, path := newSitePreflightFixture(t, provider.Redfish, tc.mode)
			entry.RedfishChassis = fixtureRedfishChassisSpec()
			if tc.minimumSupplies != 0 {
				entry.RedfishChassis.MinimumPowerSuppliesPerSystem = tc.minimumSupplies
			}
			entry.MaxRequests = tc.budget
			profile := readPreflightProfile(path, entry)
			result := checkCloudPreflight(t.Context(), profile, entry, nil)
			completed := tc.requests > 0 && tc.issue != "request_budget_exhausted"
			if result.Completed != completed || result.Passed != (tc.issue == "") ||
				result.Issue != tc.issue || result.Requests != tc.requests || int(bmc.requests.Load()) != tc.requests {
				t.Fatalf("机箱预检结果与请求数不符，报告 %+v，BMC 请求 %d", result, bmc.requests.Load())
			}
			if result.RedfishChassis != nil && !completed {
				t.Fatal("未完成的机箱盘点提供了可归档的汇总")
			}
			if completed && (result.Objects != 2 || result.RedfishChassis == nil ||
				result.RedfishChassis.SystemsWithCompleteCoverage != tc.complete || result.RedfishChassis.SystemsMeetingMinimums != tc.meets) {
				t.Fatalf("两台设备的机箱覆盖计数不符，机箱报告 %+v", result.RedfishChassis)
			}
			if tc.requests != 0 && (bmc.logins.Load() != 1 || bmc.logouts.Load() != 1) {
				t.Fatalf("会话未按预算创建并关闭，登录 %d 次，注销 %d 次", bmc.logins.Load(), bmc.logouts.Load())
			}
		})
	}
}

func TestRedfishChassisPreflightManifest(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version int
		vendor  string
		spec    redfishChassisPreflightSpec
		valid   bool
	}{
		{"版本 3 项目绑定", 3, provider.Redfish, redfishChassisPreflightSpec{1, 2, 2}, true},
		{"未绑定项目", 2, provider.Redfish, redfishChassisPreflightSpec{1, 2, 2}, false},
		{"其他厂商", 3, provider.VSphere, redfishChassisPreflightSpec{1, 2, 2}, false},
		{"缺少最小系统数", 3, provider.Redfish, redfishChassisPreflightSpec{0, 2, 2}, false},
		{"超出组件上限", 3, provider.Redfish, redfishChassisPreflightSpec{1, 2, provider.MaxBareMetalChassisComponents + 1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := cloudPreflightCase{Name: "rack", Provider: tc.vendor, ExpectedIdentity: "fixture", Region: "rack",
				CredentialRef: "private-ref", Kind: provider.BareMetal, MaxRequests: 12, MinimumObjects: new(1), RedfishChassis: &tc.spec}
			if tc.vendor == provider.VSphere {
				entry.Kind = provider.Instance
			}
			manifest := cloudPreflightManifest{Version: tc.version, Cases: []cloudPreflightCase{entry}}
			if tc.version == 3 {
				manifest.Tenant, manifest.Project, manifest.Cases[0].Account = "lab", "compute", "rack"
			}
			_, err := readCloudPreflightManifest(marshalReleasePreflightFixture(t, manifest))
			if (err == nil) != tc.valid {
				t.Fatalf("机箱预检清单验证结果不符，错误 %v", err)
			}
		})
	}
}
