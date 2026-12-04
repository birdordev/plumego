package redfish

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceRedfishFirmwareInventory(t *testing.T) {
	for _, tc := range []struct {
		name, fault  string
		enabled      bool
		want         provider.FailureKind
		managerReads int32
	}{
		{name: "disabled"},
		{name: "reported versions", enabled: true, managerReads: 1},
		{name: "different system", fault: "other-system", enabled: true, want: provider.PreconditionFailed, managerReads: 1},
		{name: "mismatched manager self link", fault: "manager-self", enabled: true, want: provider.InvalidResponse, managerReads: 1},
		{name: "remote target", fault: "foreign", enabled: true, want: provider.InvalidResponse},
		{name: "unrelated local target", fault: "account-service", enabled: true, want: provider.InvalidResponse},
		{name: "duplicate target", fault: "duplicate", enabled: true, want: provider.InvalidResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := &hardwareObservationFixture{fault: tc.fault, bios: "P79 v1.45 (2017/12/06)"}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fixture.serve(t, w, r)
			}))
			t.Cleanup(server.Close)
			cfg := Config{Endpoint: server.URL, UUID: observationServiceUUID, Site: "rack",
				User: "readonly-observer", Password: "fixture-do-not-publish"}
			if tc.enabled {
				if err := json.Unmarshal([]byte(`{"inventory_firmware":true}`), &cfg); err != nil {
					t.Fatal(err)
				}
			}
			client, err := Connect(t.Context(), cfg, server.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			page, err := client.Discover(t.Context(), provider.Scope{Provider: provider.Redfish,
				RemoteIdentity: cfg.Identity(), Region: cfg.Site, Kind: provider.BareMetal}, "")
			if read := fixture.managerReads.Load(); read != tc.managerReads {
				t.Errorf("BMC 管理器读取次数为 %d，期望 %d", read, tc.managerReads)
			}
			if tc.want != "" {
				if !provider.IsFailure(err, tc.want) || len(page.Objects) != 0 {
					t.Fatalf("期望 %s 并放弃当前盘点，实际 %v", tc.want, err)
				}
				return
			}
			if err != nil || len(page.Objects) != 1 {
				t.Fatalf("盘点未返回物理设备: %v", err)
			}
			result, err := json.Marshal(page.Objects[0])
			if err != nil {
				t.Fatal(err)
			}
			if !tc.enabled {
				if fixture.rootReads.Load() != 1 || strings.Contains(string(result), `"firmware"`) {
					t.Fatal("默认配置不应增加固件读取")
				}
				return
			}
			expected := `"firmware":{"redfish_version":"1.16.0","bios_version":"P79 v1.45 (2017/12/06)","bmc_firmware_versions":["7.1.12.0"]}`
			if !strings.Contains(string(result), expected) || strings.Contains(string(result), "/redfish/") {
				t.Fatalf("固件版本摘要不完整或含私有路径: %s", result)
			}
		})
	}
}
