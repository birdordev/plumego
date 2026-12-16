package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMySQLInventorySources(t *testing.T) {
	dir := t.TempDir()
	source := mysqlInventorySource{Name: "mysql-local", MySQL: "/usr/bin/mysql", Socket: "/run/mysql.sock",
		DefaultsFile: "/etc/mysql/collector.cnf", ServerUUID: "11111111-2222-3333-4444-555555555555"}
	path := filepath.Join(dir, "collector.json")
	config := collectorConfig{TokenFile: filepath.Join(dir, "token"), MySQLInventorySources: []mysqlInventorySource{source}}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readCollectorConfig(path)
	if err != nil || len(loaded.MySQLInventorySources) != 1 {
		t.Fatalf("mysql-only collector config: %v", err)
	}
	duplicate := source
	duplicate.Name = "other"
	if validMySQLInventorySources([]mysqlInventorySource{source, duplicate}) {
		t.Fatal("duplicate identities accepted")
	}
}

func TestLiveMySQLInstanceInventory(t *testing.T) {
	client := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_CLIENT")
	if client == "" {
		t.Skip("requires an isolated MySQL 8.0 or 8.4 fixture")
	}
	source := mysqlInventorySource{Name: "mysql-local", MySQL: client, Socket: os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_SOCKET"),
		DefaultsFile: os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_OPTIONS"), ServerUUID: os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_UUID")}
	if !validMySQLInventorySources([]mysqlInventorySource{source}) {
		t.Fatal("invalid live fixture config")
	}
	items, err := collectRuntime(context.Background(), collectorConfig{MySQLInventorySources: []mysqlInventorySource{source}})
	if err != nil || !(Report{Sequence: 1, Resources: &items}).valid() {
		t.Fatalf("collect inventory: %v", err)
	}
	instance := items[0].MySQLInventory.Instance
	if instance == nil || !instance.ReadOnly || !instance.SuperReadOnly || instance.DatabaseCount != 66 ||
		len(instance.Databases) != 64 || instance.Databases[0].Name != "catalog_00" || instance.Databases[63].Name != "catalog_63" ||
		instance.Databases[0].Charset != "utf8mb4" || instance.Databases[0].Collation != "utf8mb4_0900_ai_ci" {
		t.Fatalf("unexpected live inventory: %+v", instance)
	}
	raw, err := json.Marshal(items)
	if err != nil || strings.Contains(string(raw), source.ServerUUID) || strings.Contains(string(raw), source.DefaultsFile) ||
		strings.Contains(string(raw), source.Socket) || strings.Contains(string(raw), "private_db") {
		t.Fatalf("invalid snapshot metadata: %v", err)
	}
	source.ServerUUID = "11111111-2222-3333-4444-555555555555"
	items, err = collectRuntime(context.Background(), collectorConfig{MySQLInventorySources: []mysqlInventorySource{source}})
	if !errors.Is(err, errObservation) || !strings.Contains(err.Error(), "identity mismatch") || !(Report{Sequence: 1, Resources: &items}).valid() ||
		items[0].MySQLInventory.Status != "unavailable" || items[0].MySQLInventory.Instance != nil {
		t.Fatalf("mismatched instance did not fail closed: %v", err)
	}
}
