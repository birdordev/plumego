package commands

import (
	"encoding/json"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func fixtureRedfishStorageSpec() *redfishStoragePreflightSpec {
	return &redfishStoragePreflightSpec{Systems: []redfishStorageSystemSpec{
		{UUID: fixtureRedfishSystemOne, ExpectedInstalledDrives: 1, MinimumRawCapacityBytes: fixtureRedfishDriveBytes},
		{UUID: fixtureRedfishSystemTwo, ExpectedInstalledDrives: 2, MinimumRawCapacityBytes: 2 * fixtureRedfishDriveBytes, MaximumWarningDrives: 1},
	}}
}

func TestAcceptanceRedfishStoragePreflight(t *testing.T) {
	t.Parallel()
	const unverified = "redfish_storage_coverage_unverified"
	for _, tc := range []struct {
		name, mode, issue string
		budget, requests  int
		edit              func(*cloudPreflightCase)
	}{
		{name: "两台批准设备", mode: "session storage", budget: 14, requests: 14},
		{name: "同时采集处理器和内存", mode: "session processors and memory and storage", budget: 22, requests: 22,
			edit: func(c *cloudPreflightCase) {
				c.RedfishMemory, c.RedfishProcessors = fixtureRedfishMemorySpec(), fixtureRedfishProcessorSpec()
			}},
		{name: "盘数不符", mode: "session storage absent drive", budget: 14, requests: 14, issue: unverified},
		{name: "未装盘的槽位不计入", mode: "session storage absent drive", budget: 14, requests: 14, edit: func(c *cloudPreflightCase) {
			c.RedfishStorage.Systems[1].ExpectedInstalledDrives = 1
			c.RedfishStorage.Systems[1].MinimumRawCapacityBytes = fixtureRedfishDriveBytes
		}},
		{name: "缺少存储集合", mode: "session storage unreported", budget: 14, requests: 10, issue: unverified},
		{name: "有磁盘未报告容量", mode: "session storage missing capacity", budget: 14, requests: 14, issue: unverified},
		{name: "容量不足", mode: "session storage", budget: 14, requests: 14, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishStorage.Systems[0].MinimumRawCapacityBytes++
		}},
		{name: "健康状态不完整", mode: "session storage unknown health", budget: 14, requests: 14, issue: unverified},
		{name: "告警超出批准额度", mode: "session storage", budget: 14, requests: 14, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishStorage.Systems[1].MaximumWarningDrives = 0
		}},
		{name: "严重故障默认拒绝", mode: "session storage critical", budget: 14, requests: 14, issue: unverified},
		{name: "允许明确批准的严重故障", mode: "session storage critical", budget: 14, requests: 14, edit: func(c *cloudPreflightCase) {
			c.RedfishStorage.Systems[1].MaximumCriticalDrives = 1
		}},
		{name: "有额外设备", mode: "session storage", budget: 14, requests: 14, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishStorage.Systems, c.MinimumObjects = c.RedfishStorage.Systems[:1], new(1)
		}},
		{name: "换机拒绝", mode: "session storage", budget: 14, requests: 14, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishStorage.Systems[1].UUID = fixtureRedfishUUID
		}},
		{name: "保留会话注销预算", mode: "session storage", budget: 13, requests: 13, issue: "request_budget_exhausted"},
		{name: "站点未开启采集", budget: 14, issue: "redfish_storage_inventory_disabled"},
		{name: "常规预检沿用站点采集配置", mode: "session storage", budget: 14, requests: 14, edit: func(c *cloudPreflightCase) {
			c.RedfishStorage = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bmc, entry, path := newSitePreflightFixture(t, provider.Redfish, tc.mode)
			entry.RedfishStorage, entry.MaxRequests = fixtureRedfishStorageSpec(), tc.budget
			if tc.edit != nil {
				tc.edit(&entry)
			}
			result := checkCloudPreflight(t.Context(), readPreflightProfile(path, entry), entry, nil)
			completed := tc.requests != 0 && tc.issue != "request_budget_exhausted"
			if result.Passed != (tc.issue == "") || result.Issue != tc.issue || result.Completed != completed ||
				result.Requests != tc.requests || int(bmc.requests.Load()) != tc.requests ||
				(result.RedfishStorage != nil) != (completed && entry.RedfishStorage != nil) {
				t.Fatalf("存储预检结果异常：%+v，实际请求 %d", result, bmc.requests.Load())
			}
			if tc.requests != 0 && (bmc.logins.Load() != 1 || bmc.logouts.Load() != 1) {
				t.Fatal("存储预检未保留会话注销额度")
			}
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{fixtureRedfishSystemOne, fixtureRedfishSystemTwo, fixtureSessionToken, "private-drive-serial", "/redfish/v1/"} {
				if strings.Contains(string(body), private) {
					t.Fatal("存储报告保留了 BMC 令牌、设备原始标识或路径")
				}
			}
		})
	}
}

func TestRedfishStoragePreflightManifest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*cloudPreflightManifest)
		valid bool
	}{
		{name: "批准清单", valid: true},
		{name: "旧版本", edit: func(m *cloudPreflightManifest) { m.Version, m.Tenant, m.Project, m.Cases[0].Account = 2, "", "", "" }},
		{name: "设备重复", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishStorage.Systems[1].UUID = fixtureRedfishSystemOne
		}},
		{name: "缺少容量门槛", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishStorage.Systems[0].MinimumRawCapacityBytes = 0
		}},
		{name: "设备数大于批准清单", edit: func(m *cloudPreflightManifest) { m.Cases[0].MinimumObjects = new(3) }},
		{name: "盘数大于采集上限", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishStorage.Systems[0].ExpectedInstalledDrives = provider.MaxBareMetalDrives + 1
		}},
		{name: "严重故障额度大于批准盘数", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishStorage.Systems[0].MaximumCriticalDrives = 2
		}},
		{name: "负数故障额度", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishStorage.Systems[0].MaximumWarningDrives = -1
		}},
		{name: "超过请求上限", edit: func(m *cloudPreflightManifest) { m.Cases[0].MaxRequests = 4097 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := cloudPreflightCase{Name: "rack", Provider: provider.Redfish, Account: "rack", CredentialRef: "fixture/rack",
				ExpectedIdentity: "redfish:" + fixtureRedfishUUID + ":rack", Region: "rack", Kind: provider.BareMetal,
				MinimumObjects: new(2), MaxRequests: 4096, RedfishStorage: fixtureRedfishStorageSpec()}
			manifest := cloudPreflightManifest{Version: 3, Tenant: "lab", Project: "compute", Cases: []cloudPreflightCase{entry}}
			if tc.edit != nil {
				tc.edit(&manifest)
			}
			parsed, err := readCloudPreflightManifest(marshalReleasePreflightFixture(t, manifest))
			if (err == nil) != tc.valid || tc.valid && !parsed.Cases[0].requiresAccountOwnership() {
				t.Fatalf("物理盘批准清单或归属策略不符：%v", err)
			}
		})
	}
}
