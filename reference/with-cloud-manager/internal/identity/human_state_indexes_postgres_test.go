package identity

import (
	"errors"
	"testing"

	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceHumanIdentityIndexes(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := MigrateBrowserSessions(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := MigrateServiceTokens(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE INDEX cmp_browser_sessions_principal ON cmp_browser_sessions (tenant_id,expires_at)")
	if err := MigrateHumanIdentityIndexes(ctx, db); !errors.Is(err, ErrHumanIdentityIndexConflict) {
		t.Fatalf("conflicting index was not rejected: %v", err)
	}
	exec("DROP INDEX cmp_browser_sessions_principal")
	for range 2 {
		if err := MigrateHumanIdentityIndexes(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	var usable int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_index WHERE indisvalid AND indisready AND indislive
		AND indexrelid IN (to_regclass('cmp_browser_sessions_principal'),to_regclass('cmp_memberships_principal'),
			to_regclass('cmp_service_tokens_principal_live'))`).Scan(&usable)
	if err != nil || usable != 3 {
		t.Fatalf("usable identity indexes=%d error=%v", usable, err)
	}
}
