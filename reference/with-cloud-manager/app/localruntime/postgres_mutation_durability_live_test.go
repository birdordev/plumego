//go:build darwin || linux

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

func TestLivePostgresMutationDurability(t *testing.T) {
	data := os.Getenv("PLUMEGO_POSTGRES_MUTATION_TEST_DATA")
	if data == "" {
		t.Skip("requires a disposable PostgreSQL fixture for crash recovery")
	}
	bin := os.Getenv("PLUMEGO_POSTGRES_TEST_BIN")
	source := postgresInventorySource{
		Name: "main", PSQL: filepath.Join(bin, "psql"),
		Socket: os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_SOCKET"), SystemID: os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_ID"),
		CreatableRoles: []string{"durability_group"}, Memberships: []postgresMembershipTarget{{Role: "app_group", Member: "app_user"}},
	}
	admin := func(sql string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), source.PSQL, "-XwAt", "-h", source.Socket, "-U", "inventory_admin",
			"-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c", sql).CombinedOutput()
		if err != nil {
			t.Fatalf("fixture SQL failed: %s (%v)", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	setFsync := func(value string) {
		t.Helper()
		admin("ALTER SYSTEM SET fsync TO " + value)
		admin("SELECT pg_reload_conf()")
		deadline := time.Now().Add(5 * time.Second)
		for admin("SHOW fsync") != value {
			if time.Now().After(deadline) {
				t.Fatalf("fsync did not become %s", value)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	admin(`CREATE FUNCTION plumego_role_ops.check_commit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('synchronous_commit') NOT IN ('on','remote_apply') THEN
        RAISE EXCEPTION 'async membership receipt';
    END IF;
    IF current_setting('client_min_messages') <> 'warning' THEN
        RAISE EXCEPTION 'mutation diagnostics disabled';
    END IF;
    RAISE WARNING 'fixture commit diagnostic';
    RETURN NEW;
END;
$$;
CREATE TRIGGER check_commit BEFORE INSERT ON plumego_role_ops.membership_receipts
FOR EACH ROW EXECUTE FUNCTION plumego_role_ops.check_commit();`)
	roles, err := postgresCreatableRoles(t.Context(), source)
	if err != nil || len(roles) != 1 {
		t.Fatalf("expected create plan: %+v %v", roles, err)
	}
	memberships, err := postgresMembershipPlans(t.Context(), source)
	if err != nil || len(memberships) != 1 {
		t.Fatalf("expected grant plan: %+v %v", memberships, err)
	}
	cfg := collectorConfig{PostgresInventorySources: []postgresInventorySource{source}}
	now := time.Now()
	role := Operation{OperationInput: OperationInput{ID: "durability-role", Plan: roles[0]}, WriteAuthorizedAt: &now}
	membership := Operation{OperationInput: OperationInput{ID: "durability-grant", Plan: memberships[0]}, WriteAuthorizedAt: &now}
	approve := func(context.Context) error { return nil }
	const scope = "mutation-durability"
	if state, sent, err := runPostgresRoleOperation(t.Context(), cfg, scope, role, true, func(context.Context) error {
		setFsync("off")
		return nil
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("role dispatch with fsync disabled: %q %t %v", state, sent, err)
	}
	if visible, err := postgresMembershipPlans(t.Context(), source); err != nil || len(visible) != 0 {
		t.Fatalf("membership plan with fsync disabled: %+v %v", visible, err)
	}
	if count := admin(`SELECT count(*) FROM pg_roles WHERE rolname='durability_group'`); count != "0" {
		t.Fatalf("role exists despite fsync gate: %s", count)
	}
	setFsync("on")
	admin(`ALTER TABLE plumego_role_ops.membership_receipts SET UNLOGGED`)
	if visible, err := postgresMembershipPlans(t.Context(), source); err != nil || len(visible) != 0 {
		t.Fatalf("membership plan with unlogged receipts: %+v %v", visible, err)
	}
	admin(`ALTER TABLE plumego_role_ops.membership_receipts SET LOGGED`)
	if state, sent, err := runPostgresRoleOperation(t.Context(), cfg, scope, role, true, approve); state != postgresRoleCreated || !sent || err != nil {
		t.Fatalf("durable role creation: %q %t %v", state, sent, err)
	}
	if state, sent, err := runPostgresMembershipOperation(t.Context(), cfg, scope, membership, true, approve); state != "" || !sent || !errors.Is(err, ErrConflict) || strings.Contains(err.Error(), "fixture commit diagnostic") {
		t.Fatalf("membership diagnostic should require readback: %q %t %v", state, sent, err)
	}
	if out, err := exec.CommandContext(t.Context(), filepath.Join(bin, "pg_ctl"), "-D", data, "-l", filepath.Join(data, "restart.log"), "-m", "immediate", "-w", "restart").CombinedOutput(); err != nil {
		t.Fatalf("crash recovery: %s (%v)", out, err)
	}
	if state, sent, err := runPostgresRoleOperation(t.Context(), cfg, scope, role, false, nil); state != postgresRoleCreated || sent || err != nil {
		t.Fatalf("role after crash recovery: %q %t %v", state, sent, err)
	}
	if state, sent, err := runPostgresMembershipOperation(t.Context(), cfg, scope, membership, false, nil); state != "membership_granted" || sent || err != nil {
		t.Fatalf("membership after crash recovery: %q %t %v", state, sent, err)
	}
}
