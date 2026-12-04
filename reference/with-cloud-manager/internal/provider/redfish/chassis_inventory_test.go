package redfish

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

const chassisInventoryRack = "/redfish/v1/Chassis/fixture-rack"
const chassisInventoryShared = "/redfish/v1/Chassis/fixture-shared"
const chassisInventoryModernFans = chassisInventoryRack + "/ThermalSubsystem/Fans"
const chassisInventoryModernSupplies = chassisInventoryRack + "/PowerSubsystem/PowerSupplies"

func TestAcceptanceRedfishChassisHealth(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		failure provider.FailureKind
	}{
		{name: "disabled"},
		{name: "mixed", enabled: true},
		{name: "modern power supplies", enabled: true},
		{name: "no links", enabled: true},
		{name: "unverified links", enabled: true},
		{name: "empty supported collection", enabled: true},
		{name: "untrusted chassis host", enabled: true, failure: provider.InvalidResponse},
		{name: "untrusted backlink", enabled: true, failure: provider.InvalidResponse},
		{name: "mismatched component collection", enabled: true, failure: provider.InvalidResponse},
		{name: "mismatched fan continuation", enabled: true, failure: provider.InvalidResponse},
		{name: "duplicate legacy power supply", enabled: true, failure: provider.InvalidResponse},
		{name: "modern read throttled", enabled: true, failure: provider.Throttled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			const service = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				username, password, authenticated := r.BasicAuth()
				if r.Method != http.MethodGet || (r.URL.Path == rootPath && authenticated) ||
					(r.URL.Path != rootPath && (!authenticated || username != "fixture-reader" || password != "fixture-password")) {
					t.Error("机箱盘点使用了非预期方法或凭据")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				body, status := chassisInventoryFixture(r.URL.RequestURI(), service, tc.name)
				if status == http.StatusNotFound {
					t.Errorf("机箱盘点读取了未绑定或已被替代的路径 %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				if _, err := w.Write([]byte(body)); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			cfg := Config{Endpoint: server.URL, UUID: service, Site: "rack", User: "fixture-reader",
				Password: "fixture-password", InventoryChassisHealth: tc.enabled}
			client, err := ConnectWithReadBudget(t.Context(), cfg, server.Client().Transport, func(_ context.Context, identity bool) error {
				if !identity {
					reads.Add(1)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			page, err := client.Discover(t.Context(), provider.Scope{Provider: provider.Redfish, RemoteIdentity: cfg.Identity(),
				Region: cfg.Site, Kind: provider.BareMetal}, "")
			if tc.failure != "" {
				if !provider.IsFailure(err, tc.failure) || len(page.Objects) != 0 {
					t.Fatalf("期望完整拒绝失败盘点 %s，实际 %v (%v)", tc.failure, page, err)
				}
				return
			}
			if err != nil || len(page.Objects) != 1 {
				t.Fatalf("盘点未返回已验证物理系统: %+v (%v)", page, err)
			}
			if !tc.enabled || tc.name == "no links" {
				if page.Objects[0].BareMetal != nil || reads.Load() != 2 {
					t.Fatal("关闭或未公布机箱信息时，应沿用基础盘点请求")
				}
				return
			}
			details := page.Objects[0].BareMetal
			if details == nil || details.ChassisHealth == nil {
				t.Fatal("盘点未记录机箱归属结果")
			}
			assertChassisInventoryFixture(t, tc.name, details.ChassisHealth)
		})
	}
}

func assertChassisInventoryFixture(t *testing.T, scenario string, result *provider.BareMetalChassisHealth) {
	t.Helper()
	if result.UnverifiedChassis != 1 {
		t.Fatalf("共享机箱归属不匹配: %+v", result)
	}
	if scenario == "unverified links" {
		if result.VerifiedChassis != 0 || result.Fans != nil || result.PowerSupplies != nil {
			t.Fatalf("无可验证机箱的摘要不正确: %+v", result)
		}
		return
	}
	if result.VerifiedChassis != 1 || result.Fans == nil || result.PowerSupplies == nil {
		t.Fatalf("经核验机箱的组件摘要缺失: %+v", result)
	}
	expectedFan := provider.BareMetalComponentHealth{ReportingChassis: 1, Count: 2, Healthy: 1, Warning: 1}
	if scenario == "empty supported collection" {
		expectedFan = provider.BareMetalComponentHealth{ReportingChassis: 1}
	}
	expectedPower := provider.BareMetalComponentHealth{ReportingChassis: 1, Count: 3, Healthy: 1, Critical: 1}
	if scenario == "modern power supplies" {
		expectedPower = provider.BareMetalComponentHealth{ReportingChassis: 1, Count: 1, Warning: 1}
	}
	if *result.Fans != expectedFan || *result.PowerSupplies != expectedPower {
		t.Fatalf("机箱组件计数不匹配，风扇 %+v，电源 %+v", *result.Fans, *result.PowerSupplies)
	}
}

func chassisInventoryFixture(uri, service, scenario string) (string, int) {
	switch uri {
	case rootPath:
		return `{"UUID":"` + service + `","Systems":{"@odata.id":"/redfish/v1/Systems"}}`, http.StatusOK
	case "/redfish/v1/Systems":
		return `{"Members@odata.count":1,"Members":[{"@odata.id":"` + fixtureSystem + `"}]}`, http.StatusOK
	case fixtureSystem:
		chassis := fmt.Sprintf(`[{"@odata.id":%q},{"@odata.id":%q}]`, chassisInventoryRack, chassisInventoryShared)
		switch scenario {
		case "no links":
			chassis = "null"
		case "unverified links":
			chassis = fmt.Sprintf(`[{"@odata.id":%q}]`, chassisInventoryShared)
		case "untrusted chassis host":
			chassis = `[{"@odata.id":"https://other.example/redfish/v1/Chassis/x"}]`
		}
		return `{"@odata.id":"` + fixtureSystem + `","UUID":"10101010-2121-4343-8282-545454545454","Name":"Fixture","SystemType":"Physical",
			"Links":{"Chassis":` + chassis + `}}`, http.StatusOK
	case chassisInventoryShared:
		extra := "/redfish/v1/Systems/sibling"
		if scenario == "untrusted backlink" {
			extra = "/redfish/v1/Managers/1"
		}
		return chassisInventoryResource(uri, "Chassis", fmt.Sprintf(`"Links":{"ComputerSystems":[{"@odata.id":%q},{"@odata.id":%q}]},"Thermal":{"@odata.id":%q}`,
			fixtureSystem, extra, uri+"/Thermal")), http.StatusOK
	case chassisInventoryRack:
		return chassisInventoryResource(uri, "Chassis", fmt.Sprintf(`"Links":{"ComputerSystems":[{"@odata.id":%q}]},
			"ThermalSubsystem":{"@odata.id":%q},"Thermal":{"@odata.id":%q},"PowerSubsystem":{"@odata.id":%q},"Power":{"@odata.id":%q}`,
			fixtureSystem, uri+"/ThermalSubsystem", uri+"/Thermal", uri+"/PowerSubsystem", uri+"/Power")), http.StatusOK
	case chassisInventoryRack + "/ThermalSubsystem":
		target := uri + "/Fans"
		if scenario == "mismatched component collection" {
			target = chassisInventoryShared + "/ThermalSubsystem/Fans"
		}
		if scenario == "modern read throttled" {
			return `{}`, http.StatusTooManyRequests
		}
		return chassisInventoryResource(uri, "ThermalSubsystem", fmt.Sprintf(`"Fans":{"@odata.id":%q}`, target)), http.StatusOK
	case chassisInventoryModernFans:
		if scenario == "empty supported collection" {
			return chassisInventoryCollection(uri, `"Members@odata.count":0,"Members":[]`), http.StatusOK
		}
		next := uri + "?$skiptoken=fan%2B9"
		if scenario == "mismatched fan continuation" {
			next = chassisInventoryShared + "/Thermal/Fans?$skiptoken=next"
		}
		return chassisInventoryCollection(uri, fmt.Sprintf(`"Members@odata.count":3,"Members":[{"@odata.id":%q}],"Members@odata.nextLink":%q`,
			uri+"/good", next)), http.StatusOK
	case chassisInventoryModernFans + "?$skiptoken=fan%2B9":
		return chassisInventoryCollection(chassisInventoryModernFans, fmt.Sprintf(`"Members@odata.count":3,"Members":[{"@odata.id":%q},{"@odata.id":%q}]`,
			chassisInventoryModernFans+"/warn", chassisInventoryModernFans+"/empty")), http.StatusOK
	case chassisInventoryModernFans + "/good":
		return chassisInventoryResource(uri, "Fan", `"Status":{"State":"Enabled","Health":"OK"}`), http.StatusOK
	case chassisInventoryModernFans + "/warn":
		return chassisInventoryResource(uri, "Fan", `"Status":{"State":"Enabled","Health":"OK","HealthRollup":"Warning"}`), http.StatusOK
	case chassisInventoryModernFans + "/empty":
		return chassisInventoryResource(uri, "Fan", `"Status":{"State":"Absent","Health":"Critical"}`), http.StatusOK
	case chassisInventoryRack + "/PowerSubsystem":
		if scenario == "modern power supplies" {
			return chassisInventoryResource(uri, "PowerSubsystem", fmt.Sprintf(`"PowerSupplies":{"@odata.id":%q}`, chassisInventoryModernSupplies)), http.StatusOK
		}
		return chassisInventoryResource(uri, "PowerSubsystem", `"PowerSupplies":null`), http.StatusOK
	case chassisInventoryModernSupplies:
		return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#PowerSupplyCollection.PowerSupplyCollection",
			"Members@odata.count":1,"Members":[{"@odata.id":%q}]}`, uri, uri+"/warn"), http.StatusOK
	case chassisInventoryModernSupplies + "/warn":
		return chassisInventoryResource(uri, "PowerSupply", `"Status":{"State":"Enabled","Health":"Warning"}`), http.StatusOK
	case chassisInventoryRack + "/Power":
		if scenario == "modern power supplies" {
			return `{}`, http.StatusNotFound
		}
		value := `"PowerSupplies@odata.count":4,"PowerSupplies":[
			{"MemberId":"psu-ok","Status":{"Health":"OK"}},
			{"MemberId":"psu-critical","Status":{"Health":"Critical"}},
			{"MemberId":"psu-unknown"},
			{"MemberId":"empty","Status":{"State":"Absent","Health":"OK"}}]`
		if scenario == "duplicate legacy power supply" {
			value = strings.Replace(value, "psu-critical", "psu-ok", 1)
		}
		return chassisInventoryResource(uri, "Power", value), http.StatusOK
	default:
		return `{}`, http.StatusNotFound
	}
}

func chassisInventoryResource(path, kind, body string) string {
	return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#%s.v1_0_0.%s",%s}`, path, kind, kind, body)
}

func chassisInventoryCollection(path, body string) string {
	return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#FanCollection.FanCollection",%s}`, path, body)
}
