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

func TestLivePostgresObjectACL(t *testing.T) {
	if os.Getenv("PLUMEGO_POSTGRES_OBJECT_ACL_FIXTURE") != "1" {
		t.Skip("requires a disposable PostgreSQL object ACL fixture")
	}
	const database = `objects=' acl\db`
	source := postgresInventorySource{Name: "main", PSQL: filepath.Join(os.Getenv("PLUMEGO_POSTGRES_TEST_BIN"), "psql"),
		Socket: os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_SOCKET"), SystemID: os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_ID"),
		DatabaseACL: []postgresDatabaseACLTarget{
			{Database: database, Role: "app_user", Privilege: "USAGE", postgresACLObject: postgresACLObject{Kind: "schema", Schema: "space schema"}},
			{Database: database, Role: "app_user", Privilege: "SELECT", postgresACLObject: postgresACLObject{Kind: "table", Schema: "space schema", Object: `Quoted"Table`}},
			{Database: database, Role: "app_user", Privilege: "USAGE", postgresACLObject: postgresACLObject{Kind: "sequence", Schema: "space schema", Object: "serial id"}},
		}}
	admin := func(sql string) string {
		t.Helper()
		conn := "dbname='" + postgresConninfoValue.Replace(database) + "'"
		out, err := exec.CommandContext(t.Context(), source.PSQL, "-XwAt", "-h", source.Socket, "-U", "inventory_admin",
			"-d", conn, "-v", "ON_ERROR_STOP=1", "-c", sql).CombinedOutput()
		if err != nil {
			t.Fatalf("fixture SQL: %s (%v)", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	isolated := source
	missing := source.DatabaseACL[0]
	missing.Database = "unavailable_acl_database"
	isolated.DatabaseACL = append(append([]postgresDatabaseACLTarget{}, source.DatabaseACL...), missing)
	if plans, err := postgresDatabaseACLPlans(t.Context(), isolated); err == nil || len(plans) != 3 {
		t.Fatalf("missing database did not stay isolated: %+v %v", plans, err)
	}
	plan := func(action, kind string) OperationPlan {
		t.Helper()
		plans, err := postgresDatabaseACLPlans(t.Context(), source)
		if err != nil || len(plans) != 3 {
			t.Fatalf("object ACL plans: %+v %v", plans, err)
		}
		for _, item := range plans {
			binding, valid := item.postgresDatabaseACLBinding()
			if item.Action == action && valid && binding.Kind == kind {
				return item
			}
		}
		t.Fatalf("missing plan for %s %s", action, kind)
		return OperationPlan{}
	}
	cfg := collectorConfig{PostgresInventorySources: []postgresInventorySource{source}}
	const scope = "fixture/object-acl"
	stale := Operation{OperationInput: OperationInput{ID: "replace-table", Plan: plan(postgresDatabaseACLGrant, "table")}}
	if state, sent, err := runPostgresDatabaseACLOperation(t.Context(), cfg, scope, stale, true, func(context.Context) error {
		admin(`ALTER TABLE "space schema"."Quoted""Table" RENAME TO original; CREATE TABLE "space schema"."Quoted""Table" (id integer)`)
		return nil
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("replacement table was not blocked: %q %t %v", state, sent, err)
	}
	admin(`DROP TABLE "space schema"."Quoted""Table"; ALTER TABLE "space schema".original RENAME TO "Quoted""Table"`)
	for _, kind := range []string{"schema", "table", "sequence"} {
		for _, transition := range []struct{ action, state string }{
			{postgresDatabaseACLGrant, "database_privilege_granted"}, {postgresDatabaseACLRevoke, "database_privilege_revoked"},
		} {
			now := time.Now()
			item := Operation{OperationInput: OperationInput{ID: kind + transition.action, Plan: plan(transition.action, kind)}, WriteAuthorizedAt: &now}
			if state, sent, err := runPostgresDatabaseACLOperation(t.Context(), cfg, scope, item, true, func(context.Context) error { return nil }); state != transition.state || !sent || err != nil {
				t.Fatalf("object ACL mutation for %s: %q %t %v", kind, state, sent, err)
			}
			if state, sent, err := runPostgresDatabaseACLOperation(t.Context(), cfg, scope, item, false, nil); state != transition.state || sent || err != nil {
				t.Fatalf("object ACL readback for %s: %q %t %v", kind, state, sent, err)
			}
		}
	}
	if count := admin(`SELECT count(*) FROM plumego_database_ops.acl_receipts`); count != "6" {
		t.Fatalf("expected six receipts in the target database, got %s", count)
	}
	if unchanged := admin(`SELECT has_table_privilege('app_user','"space schema"."Quoted""Table"','SELECT')`); unchanged != "t" {
		t.Fatal("independent direct grant was removed")
	}
}
