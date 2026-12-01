package consoletest

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func waitNativeRelayClosed(t *testing.T, db *sql.DB, grant string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		var open bool
		err := db.QueryRowContext(ctx, `SELECT relay_open FROM cmp_instance_console_grants WHERE grant_id=$1::uuid`, grant).Scan(&open)
		if err != nil {
			t.Fatalf("read native relay closure: %v", err)
		}
		if !open {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("native relay did not record closure")
		case <-tick.C:
		}
	}
}
