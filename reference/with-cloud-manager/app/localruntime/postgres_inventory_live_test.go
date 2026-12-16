//go:build linux || darwin

package localruntime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestLivePostgresInventory(t *testing.T) {
	bin := os.Getenv("PLUMEGO_POSTGRES_TEST_BIN")
	socket := os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_SOCKET")
	systemID := os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_ID")
	if bin == "" || socket == "" || systemID == "" {
		t.Skip("requires an isolated PostgreSQL inventory fixture")
	}
	source := postgresInventorySource{Name: "primary", PSQL: filepath.Join(bin, "psql"), Socket: socket, SystemID: systemID}
	cfg := collectorConfig{TokenFile: filepath.Join(socket, "agent-token"), PostgresInventorySources: []postgresInventorySource{source}}
	path := filepath.Join(t.TempDir(), "connector.json")
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = readCollectorConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	items, err := collectRuntime(t.Context(), cfg)
	if err != nil || len(items) != 1 || items[0].State != "running" {
		t.Fatalf("live collection failed: %+v, %v", items, err)
	}
	if items[0].PostgresInventory == nil || items[0].PostgresInventory.Instance == nil {
		t.Fatal("missing instance details")
	}
	instance := items[0].PostgresInventory.Instance
	if instance.Standby || instance.Version < 100000 || instance.DatabaseCount != 67 || len(instance.Databases) != 64 {
		t.Fatalf("unexpected inventory coverage: %+v", instance)
	}
	first := instance.Databases[0]
	if first.Name != "aa_orders" || first.Owner != "inventory_owner" || first.AcceptsConnections || first.ConnectionLimit != 7 {
		t.Fatalf("unexpected database metadata: %+v", first)
	}
	for _, db := range instance.Databases {
		if db.Name == "template0" || db.Name == "template1" {
			t.Fatal("template included in database inventory")
		}
	}
	published, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(published), systemID) || strings.Contains(string(published), socket) ||
		strings.Contains(string(published), source.PSQL) {
		t.Fatalf("private registration fields were published: %s", published)
	}
	page, err := queryPostgresCatalog(t.Context(), source, "", "")
	if err != nil || page == nil || !page.More || len(page.Databases) != 50 || page.Databases[0].Name != "aa_orders" {
		t.Fatalf("unexpected first catalog page: %+v, %v", page, err)
	}
	second, err := queryPostgresCatalog(t.Context(), source, "", page.Databases[49].Name)
	if err != nil || second == nil || second.More || len(second.Databases) != 17 ||
		second.Databases[0].Name <= page.Databases[49].Name {
		t.Fatalf("unexpected continuation: %+v, %v", second, err)
	}
	filtered, err := queryPostgresCatalog(t.Context(), source, "INVENTORY_OWNER", "")
	if err != nil || filtered == nil || filtered.More || len(filtered.Databases) != 1 ||
		filtered.Databases[0].Name != "aa_orders" {
		t.Fatalf("unexpected literal owner search: %+v, %v", filtered, err)
	}
	literal, err := queryPostgresCatalog(t.Context(), source, "'%_\\", "")
	if err != nil || literal == nil || len(literal.Databases) != 0 {
		t.Fatalf("quoted literal did not stay a search value: %+v, %v", literal, err)
	}

	if standbyPort := os.Getenv("PLUMEGO_POSTGRES_INVENTORY_STANDBY_PORT"); standbyPort != "" {
		port, err := strconv.Atoi(standbyPort)
		if err != nil {
			t.Fatal(err)
		}
		standby := source
		standby.Name, standby.Port = "standby", port
		replica, err := readPostgresInventory(t.Context(), standby)
		if err != nil || replica == nil || !replica.Standby || replica.DatabaseCount != instance.DatabaseCount ||
			len(replica.Databases) != len(instance.Databases) || replica.Databases[0].OID != first.OID {
			t.Fatalf("standby inventory differs from the replicated catalog: %+v, %v", replica, err)
		}
	}
	wrong := source
	wrong.Name, wrong.SystemID = "other", "1"
	items, err = collectPostgresInventory(t.Context(), []postgresInventorySource{source, wrong})
	if err == nil || items[0].PostgresInventory.Status != "observed" ||
		items[1].PostgresInventory.Status != "unavailable" || items[1].PostgresInventory.Instance != nil {
		t.Fatalf("identity mismatch was not isolated: %+v, %v", items, err)
	}
	wrong.Socket += ",external.invalid"
	if validPostgresInventorySources([]postgresInventorySource{wrong}) ||
		validPostgresInventorySources([]postgresInventorySource{source, source}) {
		t.Fatal("accepted a multiple-host socket or a duplicate registration")
	}
}
