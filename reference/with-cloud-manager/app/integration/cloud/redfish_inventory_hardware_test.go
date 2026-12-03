package cloudtest

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func redfishInventoryHardware(revision int32) string {
	memory, health := "128.5", "Warning"
	switch revision {
	case 1:
		memory, health = "256.25", "OK"
	case 2:
		memory = "-1"
	case 3:
		return ""
	}
	return `,"Manufacturer":"Fixture Systems","Model":"Rack-X7","SerialNumber":"private-serial",` +
		`"ProcessorSummary":{"Count":2,"CoreCount":32,"LogicalProcessorCount":64},` +
		`"MemorySummary":{"TotalSystemMemoryGiB":` + memory + `},"Status":{"Health":"OK","HealthRollup":"` + health + `"}`
}

func checkRedfishInventoryHardware(t *testing.T, request func(string, string, string, int, ...string) string,
	first, second string, revision *atomic.Int32, scan func() error) {
	t.Helper()
	const list = "/assets?kind=bare-metal"
	read := func(uri string) []inventory.Asset {
		t.Helper()
		var reply struct{ Data inventory.Assets }
		if err := json.Unmarshal([]byte(request(http.MethodGet, uri, "", 200)), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Data.Items
	}
	current := func(wantMemory float64, wantHealth string) {
		t.Helper()
		rows := read("project" + list + "&q=rack-x7")
		if len(rows) != 1 || rows[0].ID != first || rows[0].BareMetal == nil {
			t.Fatalf("hardware search did not find the owned system: %+v", rows)
		}
		got := rows[0].BareMetal
		if got.Manufacturer != "Fixture Systems" || got.Model != "Rack-X7" || got.MemoryGiB == nil || *got.MemoryGiB != wantMemory ||
			got.ProcessorCount == nil || *got.ProcessorCount != 2 || got.CoreCount == nil || *got.CoreCount != 32 ||
			got.LogicalProcessorCount == nil || *got.LogicalProcessorCount != 64 || got.Health != wantHealth {
			t.Fatalf("unexpected bare-metal hardware summary: %+v", got)
		}
	}
	current(128.5, "warning")
	rows := read("project" + list + "&q=" + second)
	if len(rows) != 1 || rows[0].BareMetal != nil || len(read("other"+list+"&q=rack-x7")) != 0 {
		t.Fatal("hardware inventory changed legacy visibility or crossed projects")
	}
	payload := request(http.MethodGet, "project/assets/export?kind=bare-metal&q=rack-x7", "", 200)
	records, err := csv.NewReader(strings.NewReader(payload)).ReadAll()
	if err != nil || len(records) != 2 || len(records[0]) < 7 || !slices.Equal(records[0][len(records[0])-7:],
		[]string{"manufacturer", "model", "processor_count", "core_count", "logical_processor_count", "memory_gib", "health"}) ||
		!slices.Equal(records[1][len(records[1])-7:], []string{"Fixture Systems", "Rack-X7", "2", "32", "64", "128.5", "warning"}) {
		t.Fatalf("unexpected bare-metal CSV: %q (%v)", payload, err)
	}
	if strings.Contains(request(http.MethodGet, "project"+list, "", 200), "private-serial") {
		t.Fatal("unapproved hardware information reached the asset API")
	}
	revision.Store(1)
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	current(256.25, "ok")
	var changes struct{ Data inventory.Changes }
	if err := json.Unmarshal([]byte(request(http.MethodGet, "project/assets/changes?kind=bare-metal&q=rack-x7", "", 200)), &changes); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(changes.Data.Items, func(change inventory.Change) bool {
		return change.AssetID == first && change.Action == "changed" && change.PreviousBareMetal != nil &&
			change.PreviousBareMetal.Health == "warning" && change.BareMetal != nil && change.BareMetal.Health == "ok"
	}) {
		t.Fatalf("hardware-only change did not reach project history: %+v", changes.Data)
	}
	revision.Store(2)
	if err := scan(); !provider.IsFailure(err, provider.InvalidResponse) {
		t.Fatalf("invalid hardware summary was accepted: %v", err)
	}
	current(256.25, "ok")
	revision.Store(3)
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	rows = read("project" + list + "&q=" + first)
	if len(rows) != 1 || rows[0].BareMetal != nil {
		t.Fatal("later scan retained unreported hardware details")
	}
	revision.Store(0)
}
