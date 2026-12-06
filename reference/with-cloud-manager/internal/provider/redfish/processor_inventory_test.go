package redfish

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

const processorFixturePath = fixtureSystem + "/Processors"

func TestAcceptanceRedfishProcessorInventory(t *testing.T) {
	for _, test := range []struct {
		name            string
		enabled, absent bool
		reads           int32
		failure         provider.FailureKind
	}{
		{name: "disabled", reads: 2},
		{name: "unadvertised", enabled: true, reads: 2},
		{name: "absent-system", enabled: true, absent: true, reads: 2},
		{name: "empty", enabled: true, reads: 3},
		{name: "paged", enabled: true, reads: 12},
		{name: "oversize", enabled: true, failure: provider.InvalidResponse, reads: 3},
		{name: "duplicate-socket", enabled: true, failure: provider.InvalidResponse, reads: 6},
		{name: "wrong-resource", enabled: true, failure: provider.InvalidResponse, reads: 5},
		{name: "wrong-parent", enabled: true, failure: provider.InvalidResponse, reads: 3},
		{name: "throttled", enabled: true, failure: provider.Throttled, reads: 5},
	} {
		t.Run(test.name, func(t *testing.T) {
			const service = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
			fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("处理器盘点发送了 %s", r.Method)
				}
				body, status := processorInventoryFixture(r.URL.RequestURI(), service, test.name, test.absent)
				if status == http.StatusNotFound {
					t.Errorf("处理器盘点访问了范围外的资源 %s", r.URL.Path)
				}
				if status == http.StatusTooManyRequests {
					w.Header().Set("Retry-After", "7")
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(fixture.Close)
			var reads atomic.Int32
			cfg := Config{Endpoint: fixture.URL, Site: "rack", UUID: service, User: "reader", Password: "fixture", InventoryProcessors: test.enabled}
			client, err := ConnectWithReadBudget(t.Context(), cfg, fixture.Client().Transport, func(_ context.Context, identity bool) error {
				if !identity {
					reads.Add(1)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			page, err := client.Discover(t.Context(), provider.Scope{Provider: provider.Redfish, RemoteIdentity: cfg.Identity(), Region: "rack", Kind: provider.BareMetal}, "")
			if reads.Load() != test.reads {
				t.Fatalf("得到 %d 次受控读取，期望 %d：%v", reads.Load(), test.reads, err)
			}
			if test.failure != "" {
				if !provider.IsFailure(err, test.failure) || len(page.Objects) != 0 {
					t.Fatalf("应拒绝无效盘点：%+v %v", page, err)
				}
				return
			}
			if err != nil || len(page.Objects) != 1 || page.Objects[0].BareMetal == nil {
				t.Fatalf("缺少整机盘点：%+v %v", page, err)
			}
			processors := page.Objects[0].BareMetal.Processors
			switch test.name {
			case "empty":
				if processors == nil || processors.Members != 0 {
					t.Fatalf("空集合未被确认：%+v", processors)
				}
			case "paged":
				checkProcessorProjection(t, processors)
			default:
				if processors != nil {
					t.Fatalf("未开放处理器观测时仍返回明细：%+v", processors)
				}
			}
		})
	}
}

func checkProcessorProjection(t *testing.T, p *provider.BareMetalProcessors) {
	t.Helper()
	if p == nil || p.Members != 8 || p.Installed != 5 || p.Absent != 1 || p.Other != 1 || p.Unclassified != 1 ||
		p.Healthy != 1 || p.Warning != 1 || p.Critical != 2 || p.UnknownHealth != 1 {
		t.Fatalf("处理器分类不符合预期：%+v", p)
	}
	if !slices.Equal(p.FaultSockets, []provider.BareMetalProcessorFault{{Socket: "CPU 1", Health: "warning"}, {Socket: "CPU 2", Health: "critical"}}) {
		t.Fatalf("故障插槽未稳定排序或未过滤无效位置：%+v", p.FaultSockets)
	}
	data, err := json.Marshal(p)
	if err != nil || strings.Contains(string(data), "private-processor-serial") || strings.Contains(string(data), processorFixturePath) {
		t.Fatalf("序列号或 BMC 路径进入了处理器摘要：%s %v", data, err)
	}
}

func processorInventoryFixture(path, service, scenario string, absent bool) (string, int) {
	const ok = http.StatusOK
	switch path {
	case rootPath:
		return fmt.Sprintf(`{"UUID":%q,"Systems":{"@odata.id":"/redfish/v1/Systems"}}`, service), ok
	case "/redfish/v1/Systems":
		return fmt.Sprintf(`{"Members@odata.count":1,"Members":[{"@odata.id":%q}]}`, fixtureSystem), ok
	case fixtureSystem:
		processors := fmt.Sprintf(`{"@odata.id":%q}`, processorFixturePath)
		if scenario == "unadvertised" {
			processors = "null"
		}
		state := "Enabled"
		if absent {
			state = "Absent"
		}
		return fmt.Sprintf(`{"@odata.id":%q,"UUID":"10101010-2121-4343-8282-545454545454","Name":"Fixture",
			"SystemType":"Physical","ProcessorSummary":{"Count":5},"Processors":%s,"Status":{"State":%q}}`, fixtureSystem, processors, state), ok
	case processorFixturePath:
		switch scenario {
		case "empty":
			return processorFixtureCollection(0, "", nil), ok
		case "oversize":
			return processorFixtureCollection(257, "", nil), ok
		case "wrong-parent":
			return processorFixtureCollection(1, "", []string{"/redfish/v1/Systems/other/Processors/0"}), ok
		default:
			return processorFixtureCollection(8, processorFixturePath+"?$skip=2", []string{processorFixturePath + "/2", processorFixturePath + "/1"}), ok
		}
	case processorFixturePath + "?$skip=2":
		return processorFixtureCollection(8, "", []string{processorFixturePath + "/3", processorFixturePath + "/4", processorFixturePath + "/5",
			processorFixturePath + "/6", processorFixturePath + "/7", processorFixturePath + "/8"}), ok
	case processorFixturePath + "/2":
		switch scenario {
		case "wrong-resource":
			return processorFixtureMember(processorFixturePath+"/invalid", "CPU", "CPU 2", "Enabled", "OK"), ok
		case "throttled":
			return `{}`, http.StatusTooManyRequests
		default:
			return processorFixtureMember(path, "CPU", "CPU 2", "UnavailableOffline", "Critical"), ok
		}
	case processorFixturePath + "/1":
		socket := "CPU 1"
		if scenario == "duplicate-socket" {
			socket = "cpu 2"
		}
		return processorFixtureMember(path, "CPU", socket, "Enabled", "Warning"), ok
	case processorFixturePath + "/3":
		return processorFixtureMember(path, "CPU", "CPU 3", "Absent", ""), ok
	case processorFixturePath + "/4":
		return processorFixtureMember(path, "GPU", "CPU 1", "Enabled", "Critical"), ok
	case processorFixturePath + "/5":
		return processorFixtureMember(path, "CPU", "CPU 4", "Enabled", "OK"), ok
	case processorFixturePath + "/6":
		return processorFixtureMember(path, "CPU", "CPU 5", "Enabled", ""), ok
	case processorFixturePath + "/7":
		return processorFixtureMember(path, "CPU", "=invalid", "Disabled", "Critical"), ok
	case processorFixturePath + "/8":
		return processorFixtureMember(path, "", "", "", ""), ok
	default:
		return `{}`, http.StatusNotFound
	}
}

func processorFixtureCollection(total int, next string, paths []string) string {
	links := make([]string, len(paths))
	for i, path := range paths {
		links[i] = fmt.Sprintf(`{"@odata.id":%q}`, path)
	}
	return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#ProcessorCollection.ProcessorCollection","Members@odata.count":%d,
		"Members@odata.nextLink":%q,"Members":[%s]}`, processorFixturePath, total, next, strings.Join(links, ","))
}

func processorFixtureMember(path, processorType, socket, state, health string) string {
	return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#Processor.v1_21_0.Processor","ProcessorType":%q,"Socket":%q,
		"Status":{"State":%q,"Health":%q},"SerialNumber":"private-processor-serial"}`, path, processorType, socket, state, health)
}
