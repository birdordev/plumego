//go:build linux || darwin

package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestLiveMySQLObjectACLReadback(t *testing.T) {
	writer := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_OBJECT_ACL_OPTIONS")
	if writer == "" {
		t.Skip("requires a disposable MySQL object-grant fixture")
	}
	client := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_CLIENT")
	socket := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_SOCKET")
	source := mysqlInventorySource{Name: "main", MySQL: client, DefaultsFile: os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_OPTIONS"),
		Socket: socket, ServerUUID: os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_UUID"), ACLOptions: writer,
		ACLTargets: []mysqlACLTarget{
			{Database: "app_data", User: "raceuser", Host: "%", Privilege: "SELECT", Kind: "column", Object: "accounts", Column: "DisplayName"},
			{Database: "app_data", User: "responseuser", Host: "%", Privilege: "EXECUTE", Kind: "procedure", Object: "RefreshReport"},
		}}
	admin := func(statement string) {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), client, "--no-defaults", "--socket="+socket, "-uroot", "-Nse", statement).CombinedOutput()
		if err != nil {
			t.Fatalf("fixture SQL: %v %s", err, out)
		}
	}
	now := time.Now()
	opFor := func(user string, profile mysqlInventorySource) Operation {
		t.Helper()
		plans, err := mysqlACLPlans(t.Context(), profile)
		if err != nil {
			t.Fatal(err)
		}
		for _, plan := range plans {
			if plan.Source == user+"@%" && plan.Action == mysqlDatabaseACLGrant {
				return Operation{OperationInput: OperationInput{ID: user, Plan: plan}, WriteAuthorizedAt: &now}
			}
		}
		t.Fatalf("no object grant plan for %s", user)
		return Operation{}
	}
	cfg := collectorConfig{MySQLInventorySources: []mysqlInventorySource{source}}
	race := opFor("raceuser", source)
	if state, sent, err := runMySQLDatabaseACL(t.Context(), cfg, race, true, func(context.Context) error {
		admin("GRANT UPDATE (DisplayName) ON app_data.accounts TO 'raceuser'@'%'")
		return nil
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("external column drift: %q %t %v", state, sent, err)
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
	change := opFor("responseuser", source)
	if state, sent, err := runMySQLDatabaseACL(t.Context(), cfg, change, true, func(context.Context) error {
		return nil
	}); state != "" || !sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("lost object response: %q %t %v", state, sent, err)
	}
	if state, sent, err := runMySQLDatabaseACL(t.Context(), cfg, change, false, nil); state != "database_privilege_granted" || sent || err != nil {
		t.Fatalf("read-only object recovery: %q %t %v", state, sent, err)
	}
	admin("GRANT ALTER ROUTINE ON PROCEDURE app_data.RefreshReport TO 'responseuser'@'%'")
	if state, sent, err := runMySQLDatabaseACL(t.Context(), cfg, change, false, nil); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("readback ignored another changed routine privilege: %q %t %v", state, sent, err)
	}
}
