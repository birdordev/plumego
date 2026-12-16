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

func TestLivePostgresRoleReadback(t *testing.T) {
	if os.Getenv("PLUMEGO_POSTGRES_ROLE_FIXTURE") != "1" {
		t.Skip("requires a disposable PostgreSQL role-creation fixture")
	}
	source := postgresInventorySource{Name: "main", PSQL: filepath.Join(os.Getenv("PLUMEGO_POSTGRES_TEST_BIN"), "psql"),
		Socket: os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_SOCKET"), SystemID: os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_ID"),
		CreatableRoles: []string{"app_readback", "app_race"}}
	cfg := collectorConfig{PostgresInventorySources: []postgresInventorySource{source}}
	scope := "fixture\x00project\x00connector"
	postgresAdmin := func(query string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), source.PSQL, "-XwAt", "-h", source.Socket, "-U", "inventory_admin", "-d", "postgres", "-c", query).CombinedOutput()
		if err != nil {
			t.Fatalf("test SQL: %s (%v)", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	op := Operation{OperationInput: OperationInput{ID: "readback", Plan: postgresRolePlan(source.Name, source.generation(), "app_readback")}}
	if state, sent, err := runPostgresRoleOperation(t.Context(), cfg, scope, op, true, func(context.Context) error { return ErrConflict }); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("write after denied authorization: %s %t %v", state, sent, err)
	}
	if got := postgresAdmin("SELECT count(*) FROM pg_roles WHERE rolname='app_readback'"); got != "0" {
		t.Fatalf("denied role was created: %s", got)
	}

	now := time.Now()
	op.WriteAuthorizedAt = &now
	if state, sent, err := runPostgresRoleOperation(t.Context(), cfg, scope, op, true, func(context.Context) error { return nil }); state != postgresRoleCreated || !sent || err != nil {
		t.Fatalf("approved role: %s %t %v", state, sent, err)
	}
	if state, sent, err := runPostgresRoleOperation(t.Context(), cfg, scope, op, false, nil); state != postgresRoleCreated || sent || err != nil {
		t.Fatalf("receipt readback: %s %t %v", state, sent, err)
	}
	if state, sent, err := runPostgresRoleOperation(t.Context(), cfg, scope+"-other", op, false, nil); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("other connector accepted receipt: %s %t %v", state, sent, err)
	}

	race := Operation{OperationInput: OperationInput{ID: "race", Plan: postgresRolePlan(source.Name, source.generation(), "app_race")}}
	if state, sent, err := runPostgresRoleOperation(t.Context(), cfg, scope, race, true, func(context.Context) error {
		postgresAdmin("CREATE ROLE app_race LOGIN")
		return nil
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("write after concurrent role creation: %s %t %v", state, sent, err)
	}
	if got := postgresAdmin("SELECT count(*) FROM pg_roles WHERE rolname='app_race' AND rolcanlogin AND shobj_description(oid,'pg_authid') IS NULL"); got != "1" {
		t.Fatalf("competing role was modified: %s", got)
	}
}
