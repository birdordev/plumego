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

func TestLiveMySQLDatabaseACLReadback(t *testing.T) {
	writer := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_ACL_OPTIONS")
	if writer == "" {
		t.Skip("requires a disposable MySQL direct-grant fixture")
	}
	client := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_CLIENT")
	socket := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_SOCKET")
	source := mysqlInventorySource{Name: "main", MySQL: client, DefaultsFile: os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_OPTIONS"),
		Socket: socket, ServerUUID: os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_UUID"), ACLOptions: writer,
		ACLTargets: []mysqlACLTarget{
			{Database: "app_data", User: "raceacl", Host: "%", Privilege: "SELECT"},
			{Database: "app_data", User: "checkacl", Host: "%", Privilege: "SELECT"},
		}}
	if !validMySQLInventorySources([]mysqlInventorySource{source}) {
		t.Fatal("invalid MySQL fixture")
	}
	admin := func(statement string) {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), client, "--no-defaults", "--socket="+socket, "-uroot", "-Nse", statement).CombinedOutput()
		if err != nil {
			t.Fatalf("MySQL fixture: %v %s", err, out)
		}
	}
	now := time.Now()
	opFor := func(user string, source mysqlInventorySource) Operation {
		t.Helper()
		plans, err := mysqlACLPlans(t.Context(), source)
		if err != nil {
			t.Fatal(err)
		}
		for _, plan := range plans {
			if plan.Source == user+"@%" && plan.Action == mysqlDatabaseACLGrant {
				return Operation{OperationInput: OperationInput{ID: user, Plan: plan}, WriteAuthorizedAt: &now}
			}
		}
		t.Fatalf("no grant plan for %s", user)
		return Operation{}
	}
	cfg := collectorConfig{MySQLInventorySources: []mysqlInventorySource{source}}
	race := opFor("raceacl", source)
	if state, sent, err := runMySQLDatabaseACL(t.Context(), cfg, race, true, func(context.Context) error {
		admin(`GRANT UPDATE ON ` + "`app\\_data`" + `.* TO 'raceacl'@'%'`)
		return nil
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("external privilege drift: %q %t %v", state, sent, err)
	}
	wrapper := filepath.Join(t.TempDir(), "drop-write-response")
	script := "#!/bin/sh\nfor arg\ndo\n  case \"$arg\" in\n    *'PREPARE plumego_acl'*) \"$0.client\" \"$@\" > /dev/null || exit $?; exit 23;;\n  esac\ndone\nexec \"$0.client\" \"$@\"\n"
	if err := os.Symlink(client, wrapper+".client"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	source.MySQL = wrapper
	cfg.MySQLInventorySources[0] = source
	change := opFor("checkacl", source)
	if state, sent, err := runMySQLDatabaseACL(t.Context(), cfg, change, true, func(context.Context) error {
		return nil
	}); state != "" || !sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("lost response: %q %t %v", state, sent, err)
	}
	if state, sent, err := runMySQLDatabaseACL(t.Context(), cfg, change, false, nil); state != "database_privilege_granted" || sent || err != nil {
		t.Fatalf("read-only recovery: %q %t %v", state, sent, err)
	}
	admin(`GRANT DELETE ON ` + "`app\\_data`" + `.* TO 'checkacl'@'%'`)
	if state, sent, err := runMySQLDatabaseACL(t.Context(), cfg, change, false, nil); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("readback accepted a full-state mismatch: %q %t %v", state, sent, err)
	}
	opWithoutWrite := change
	opWithoutWrite.WriteAuthorizedAt = nil
	if state, sent, err := runMySQLDatabaseACL(t.Context(), cfg, opWithoutWrite, false, nil); state != "" || sent || err != nil {
		t.Fatalf("observation without authorization: %q %t %v", state, sent, err)
	}
	if strings.Contains(change.Plan.Manifest, writer) || strings.Contains(change.Plan.Manifest, source.ServerUUID) {
		t.Fatal("ACL plan contains private connection configuration")
	}
}
