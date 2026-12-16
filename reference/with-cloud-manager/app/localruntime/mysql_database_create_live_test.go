//go:build linux || darwin

package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveMySQLDatabaseCreateReadback(t *testing.T) {
	writer := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_CREATE_WRITER_OPTIONS")
	if writer == "" {
		t.Skip("requires a disposable MySQL schema-creation fixture")
	}
	client := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_CLIENT")
	source := mysqlInventorySource{Name: "main", MySQL: client, DefaultsFile: os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_OPTIONS"),
		Socket: os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_SOCKET"), ServerUUID: os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_UUID"),
		WriterOptions: writer}
	for _, name := range []string{"apprace", "appreconcile", "appmissing"} {
		source.CreateDatabases = append(source.CreateDatabases, mysqlCreateTarget{Name: name, Collation: "utf8mb4_0900_ai_ci"})
	}
	if !validMySQLInventorySources([]mysqlInventorySource{source}) {
		t.Fatal("invalid MySQL fixture")
	}
	admin := func(sql string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), client, "--no-defaults", "--socket="+source.Socket, "-uroot", "-Nse", sql).CombinedOutput()
		if err != nil {
			t.Fatalf("MySQL fixture: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	cfg := collectorConfig{MySQLInventorySources: []mysqlInventorySource{source}}
	now := time.Now()
	makeOperation := func(index int) Operation {
		target := source.CreateDatabases[index]
		return Operation{OperationInput: OperationInput{ID: target.Name, Plan: mysqlDatabaseCreatePlan(source.Name, source.generation(), target)}, WriteAuthorizedAt: &now}
	}
	race := makeOperation(0)
	if state, sent, err := runMySQLDatabaseCreate(t.Context(), cfg, "test-site", race, true, func(context.Context) error {
		return ErrConflict
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("authorization denial: %q %t %v", state, sent, err)
	}
	if state, sent, err := runMySQLDatabaseCreate(t.Context(), cfg, "test-site", race, true, func(context.Context) error {
		admin("CREATE DATABASE apprace")
		return nil
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("concurrent external create: %q %t %v", state, sent, err)
	}
	if n := admin("SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA='apprace'"); n != "0" {
		t.Fatal("an unrelated database was marked as this operation's result")
	}

	wrapper := filepath.Join(t.TempDir(), "lose-write-response")
	script := "#!/bin/sh\nfor arg\ndo\n  case \"$arg\" in\n    *'SET SESSION lock_wait_timeout=3;'*) \"$0.client\" \"$@\" > /dev/null || exit $?; exit 23;;\n  esac\ndone\nexec \"$0.client\" \"$@\"\n"
	if err := os.Symlink(client, wrapper+".client"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	source.MySQL = wrapper
	cfg.MySQLInventorySources[0] = source
	reconcile := makeOperation(1)
	if state, sent, err := runMySQLDatabaseCreate(t.Context(), cfg, "test-site", reconcile, true, func(context.Context) error {
		return nil
	}); state != "" || !sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("lost create response: %q %t %v", state, sent, err)
	}
	if state, sent, err := runMySQLDatabaseCreate(t.Context(), cfg, "test-site", reconcile, false, nil); state != mysqlDatabaseCreated || sent || err != nil {
		t.Fatalf("read-only recovery: %q %t %v", state, sent, err)
	}
	if state, sent, err := runMySQLDatabaseCreate(t.Context(), cfg, "other-site", reconcile, false, nil); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("readback accepted a foreign operation marker: %q %t %v", state, sent, err)
	}

	admin("CREATE DATABASE appmissing CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci")
	if state, sent, err := runMySQLDatabaseCreate(t.Context(), cfg, "test-site", makeOperation(2), false, nil); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("readback accepted a schema without its marker: %q %t %v", state, sent, err)
	}
}
