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

func TestLivePostgresDatabaseACL(t *testing.T) {
	if os.Getenv("PLUMEGO_POSTGRES_DATABASE_ACL_FIXTURE") != "1" {
		t.Skip("requires a disposable PostgreSQL database ACL fixture")
	}
	source := postgresInventorySource{Name: "main", PSQL: filepath.Join(os.Getenv("PLUMEGO_POSTGRES_TEST_BIN"), "psql"),
		Socket: os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_SOCKET"), SystemID: os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_ID"),
		DatabaseACL: []postgresDatabaseACLTarget{
			{Database: "acl target", Role: "app_user", Privilege: "CONNECT"},
			{Database: "acl target", Role: "app_user", Privilege: "CREATE"},
			{Database: "acl target", Role: "app_user", Privilege: "TEMPORARY"},
		}}
	cfg := collectorConfig{PostgresInventorySources: []postgresInventorySource{source}}
	admin := func(sql string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), source.PSQL, "-XwAt", "-h", source.Socket, "-U", "inventory_admin",
			"-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c", sql).CombinedOutput()
		if err != nil {
			t.Fatalf("fixture SQL: %s (%v)", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	plan := func(action, privilege string) OperationPlan {
		t.Helper()
		plans, err := postgresDatabaseACLPlans(t.Context(), source)
		if err != nil || len(plans) != 3 {
			t.Fatalf("database ACL plans: %+v %v", plans, err)
		}
		for _, candidate := range plans {
			binding, valid := candidate.postgresDatabaseACLBinding()
			if valid && candidate.Action == action && binding.Privilege == privilege {
				return candidate
			}
		}
		t.Fatalf("missing %s for %s", action, privilege)
		return OperationPlan{}
	}
	const scope = "fixture/database-acl"
	move := Operation{OperationInput: OperationInput{ID: "rename", Plan: plan(postgresDatabaseACLGrant, "CONNECT")}}
	if state, sent, err := runPostgresDatabaseACLOperation(t.Context(), cfg, scope, move, true, func(context.Context) error {
		admin(`ALTER DATABASE "acl target" RENAME TO acl_original`)
		admin(`CREATE DATABASE "acl target"`)
		return nil
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("replacement database accepted: %s %t %v", state, sent, err)
	}
	if edges := admin(`SELECT count(*) FROM pg_database d CROSS JOIN LATERAL aclexplode(d.datacl) acl
WHERE d.datname='acl target' AND acl.grantee='app_user'::regrole`); edges != "0" {
		t.Fatal("replacement database acquired a grant")
	}
	admin(`DROP DATABASE "acl target"`)
	admin(`ALTER DATABASE acl_original RENAME TO "acl target"`)
	for _, privilege := range []string{"CONNECT", "CREATE", "TEMPORARY"} {
		for _, step := range []struct{ action, status string }{
			{postgresDatabaseACLGrant, "database_privilege_granted"}, {postgresDatabaseACLRevoke, "database_privilege_revoked"},
		} {
			now := time.Now()
			op := Operation{OperationInput: OperationInput{ID: privilege + step.action, Plan: plan(step.action, privilege)}, WriteAuthorizedAt: &now}
			if state, sent, err := runPostgresDatabaseACLOperation(t.Context(), cfg, scope, op, true, func(context.Context) error {
				return nil
			}); state != step.status || !sent || err != nil {
				t.Fatalf("ACL mutation: %s %s %t %v", privilege, state, sent, err)
			}
			if state, sent, err := runPostgresDatabaseACLOperation(t.Context(), cfg, scope, op, false, nil); state != step.status || sent || err != nil {
				t.Fatalf("ACL readback: %s %s %t %v", privilege, state, sent, err)
			}
			if state, sent, err := runPostgresDatabaseACLOperation(t.Context(), cfg, scope+"-other", op, false, nil); state != "" || sent || !errors.Is(err, ErrConflict) {
				t.Fatalf("other connector accepted receipt: %s %s %t %v", privilege, state, sent, err)
			}
		}
	}
	if edges := admin(`SELECT count(*) FROM pg_database d CROSS JOIN LATERAL aclexplode(d.datacl) acl
WHERE d.datname='acl target' AND acl.grantee='app_user'::regrole AND acl.grantor='inventory_admin'::regrole`); edges != "1" {
		t.Fatal("independent grant did not survive")
	}
}
