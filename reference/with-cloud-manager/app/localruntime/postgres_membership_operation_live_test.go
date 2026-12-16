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

func TestLivePostgresMembershipReadback(t *testing.T) {
	if os.Getenv("PLUMEGO_POSTGRES_MEMBERSHIP_FIXTURE") != "1" {
		t.Skip("requires a disposable PostgreSQL membership fixture")
	}
	source := postgresInventorySource{Name: "main", PSQL: filepath.Join(os.Getenv("PLUMEGO_POSTGRES_TEST_BIN"), "psql"),
		Socket: os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_SOCKET"), SystemID: os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_ID"),
		Memberships: []postgresMembershipTarget{{Role: "app_group", Member: "app_user"}}}
	cfg := collectorConfig{PostgresInventorySources: []postgresInventorySource{source}}
	scope := "fixture\x00project\x00connector"
	siteSQL := func(query string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), source.PSQL, "-XwAt", "-h", source.Socket, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c", query).CombinedOutput()
		if err != nil {
			t.Fatalf("test SQL: %s (%v)", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	plan := func(action string) OperationPlan {
		t.Helper()
		plans, err := postgresMembershipPlans(t.Context(), source)
		if err != nil || len(plans) != 1 || plans[0].Action != action {
			t.Fatalf("expected %s membership plan: %+v %v", action, plans, err)
		}
		return plans[0]
	}
	op := Operation{OperationInput: OperationInput{ID: "race", Plan: plan(postgresMembershipGrant)}}
	if state, sent, err := runPostgresMembershipOperation(t.Context(), cfg, scope, op, true, func(context.Context) error {
		siteSQL("GRANT app_group TO app_user WITH ADMIN FALSE, INHERIT FALSE, SET TRUE GRANTED BY CURRENT_USER")
		return nil
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("concurrent membership changed by approved grant: %s %t %v", state, sent, err)
	}
	if state := siteSQL(`SELECT count(*) FROM pg_auth_members
		WHERE roleid='app_group'::regrole AND member='app_user'::regrole AND NOT inherit_option AND set_option`); state != "1" {
		t.Fatal("concurrent membership options did not survive")
	}
	if wanted, err := postgresMembershipPlans(t.Context(), source); err != nil || len(wanted) != 0 {
		t.Fatalf("unexpected plan for externally changed grant: %+v %v", wanted, err)
	}
	siteSQL("REVOKE app_group FROM app_user GRANTED BY CURRENT_USER RESTRICT")
	for _, fixture := range []struct{ action, state string }{
		{postgresMembershipGrant, "membership_granted"}, {postgresMembershipRevoke, "membership_revoked"},
	} {
		now := time.Now()
		op = Operation{OperationInput: OperationInput{ID: fixture.action, Plan: plan(fixture.action)}, WriteAuthorizedAt: &now}
		if state, sent, err := runPostgresMembershipOperation(t.Context(), cfg, scope, op, true, func(context.Context) error {
			return nil
		}); state != fixture.state || !sent || err != nil {
			t.Fatalf("approved membership mutation: %s %t %v", state, sent, err)
		}
		if state, sent, err := runPostgresMembershipOperation(t.Context(), cfg, scope, op, false, nil); state != fixture.state || sent || err != nil {
			t.Fatalf("readback after lost receipt: %s %t %v", state, sent, err)
		}
		if state, sent, err := runPostgresMembershipOperation(t.Context(), cfg, scope+"-other", op, false, nil); state != "" || sent || !errors.Is(err, ErrConflict) {
			t.Fatalf("wrong operation scope accepted: %s %t %v", state, sent, err)
		}
	}
}
