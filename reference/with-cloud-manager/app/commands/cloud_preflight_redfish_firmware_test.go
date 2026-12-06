package commands

import (
	"encoding/json"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceRedfishFirmwarePreflight(t *testing.T) {
	t.Parallel()
	const unverified = "redfish_firmware_versions_unverified"
	for _, tc := range []struct {
		name, mode, issue string
		budget, requests  int
		edit              func(*cloudPreflightCase)
	}{
		{name: "两台设备的完整版本与批准值一致", mode: "session firmware", budget: 10, requests: 10},
		{name: "BIOS 版本漂移", mode: "session firmware bios drift", budget: 10, requests: 10, issue: unverified},
		{name: "缺少 BIOS 读数", mode: "session firmware missing bios", budget: 10, requests: 10, issue: unverified},
		{name: "缺少 BMC 读数", mode: "session firmware missing bmc", budget: 10, requests: 9, issue: unverified},
		{name: "Redfish 协议版本错配", mode: "session firmware", budget: 10, requests: 10, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishFirmware.Systems[0].Firmware.RedfishVersion = "1.14.0"
		}},
		{name: "BMC 版本错配", mode: "session firmware", budget: 10, requests: 10, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishFirmware.Systems[1].Firmware.BMCFirmware[0] = "9.99"
		}},
		{name: "BMC 条目数量错配", mode: "session firmware", budget: 10, requests: 10, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishFirmware.Systems[1].Firmware.BMCFirmware = []string{fixtureFirmwareBMCTwo, fixtureFirmwareBMCTwo}
		}},
		{name: "设备替换", mode: "session firmware", budget: 10, requests: 10, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishFirmware.Systems[1].UUID = fixtureRedfishUUID
		}},
		{name: "未批准设备", mode: "session firmware", budget: 10, requests: 10, issue: unverified, edit: func(c *cloudPreflightCase) {
			c.RedfishFirmware.Systems, c.MinimumObjects = c.RedfishFirmware.Systems[:1], new(1)
		}},
		{name: "预算耗尽仍注销", mode: "session firmware", budget: 9, requests: 9, issue: "request_budget_exhausted"},
		{name: "配置未启用时零出站", mode: "session", budget: 10, issue: "redfish_firmware_inventory_disabled"},
		{name: "常规预检保留已有配置", mode: "session firmware", budget: 10, requests: 10, edit: func(c *cloudPreflightCase) {
			c.RedfishFirmware = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bmc, entry, path := newSitePreflightFixture(t, provider.Redfish, tc.mode)
			entry.RedfishFirmware, entry.MaxRequests = fixtureRedfishFirmwareSpec(), tc.budget
			if tc.edit != nil {
				tc.edit(&entry)
			}
			result := checkCloudPreflight(t.Context(), readPreflightProfile(path, entry), entry, nil)
			completed := tc.requests != 0 && tc.issue != "request_budget_exhausted"
			if result.Passed != (tc.issue == "") || result.Issue != tc.issue || result.Completed != completed ||
				result.Requests != tc.requests || int(bmc.requests.Load()) != tc.requests ||
				(result.RedfishFirmware != nil) != (completed && entry.RedfishFirmware != nil) {
				t.Fatalf("固件预检结果不符，结果=%+v，请求数=%d", result, bmc.requests.Load())
			}
			if tc.requests != 0 && (bmc.logins.Load() != 1 || bmc.logouts.Load() != 1) {
				t.Fatal("固件预检没有完成会话注销")
			}
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{fixtureRedfishSystemOne, fixtureRedfishSystemTwo, fixtureSessionToken,
				fixtureFirmwareProtocol, fixtureFirmwareBIOSOne, fixtureFirmwareBIOSTwo, fixtureFirmwareBMCOne, fixtureFirmwareBMCTwo, "/redfish/v1/"} {
				if strings.Contains(string(body), private) {
					t.Fatal("固件证据包含原始版本、设备标识、管理路径或令牌")
				}
			}
		})
	}
}

func TestRedfishFirmwarePreflightManifest(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*cloudPreflightManifest)
	}{
		{name: "批准清单"},
		{name: "旧版本", edit: func(m *cloudPreflightManifest) { m.Version, m.Tenant, m.Project, m.Cases[0].Account = 2, "", "", "" }},
		{name: "错误类型", edit: func(m *cloudPreflightManifest) { m.Cases[0].Kind = provider.Instance }},
		{name: "空设备集合", edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishFirmware.Systems = nil }},
		{name: "重复设备", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishFirmware.Systems[1].UUID = fixtureRedfishSystemOne
		}},
		{name: "缺少批准的 BIOS 版本", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishFirmware.Systems[0].Firmware.BIOSVersion = ""
		}},
		{name: "非法协议版本", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishFirmware.Systems[0].Firmware.RedfishVersion = "v1"
		}},
		{name: "BMC 版本列表未规范排序", edit: func(m *cloudPreflightManifest) {
			m.Cases[0].RedfishFirmware.Systems[0].Firmware.BMCFirmware = []string{"2.0", "1.0"}
		}},
		{name: "超过批准请求上限", edit: func(m *cloudPreflightManifest) { m.Cases[0].MaxRequests = 4097 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := cloudPreflightCase{Name: "rack", Provider: provider.Redfish, Account: "rack", CredentialRef: "fixture/rack",
				ExpectedIdentity: "redfish:" + fixtureRedfishUUID + ":rack", Region: "rack", Kind: provider.BareMetal,
				MinimumObjects: new(2), MaxRequests: 4096, RedfishFirmware: fixtureRedfishFirmwareSpec()}
			manifest := cloudPreflightManifest{Version: 3, Tenant: "lab", Project: "compute", Cases: []cloudPreflightCase{entry}}
			if tc.edit != nil {
				tc.edit(&manifest)
			}
			_, err := readCloudPreflightManifest(marshalReleasePreflightFixture(t, manifest))
			if (err == nil) != (tc.edit == nil) {
				t.Fatalf("固件批准清单校验结果不符，错误=%v", err)
			}
		})
	}
}
