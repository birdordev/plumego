package delivery

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLivePostgresStreamRecovery(t *testing.T) {
	profile := os.Getenv("CMP_TEST_POSTGRES_STREAM_RECOVERY")
	if profile == "" {
		t.Skip("requires a disposable PostgreSQL recovery target")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	intent, err := PlanPostgresStreamRestore(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	if ready, wrote := RestorePostgresStream(ctx, profile, intent, true, nil); ready || wrote {
		t.Fatal("unapproved streaming recovery made progress")
	}
	if ready, wrote := RestorePostgresStream(ctx, profile, intent, true, func(context.Context) error { return nil }); !ready || !wrote {
		t.Fatal("streaming recovery did not commit")
	}
	if ready, wrote := RestorePostgresStream(ctx, profile, intent, false, nil); !ready || wrote {
		t.Fatal("read-only streaming receipt reconciliation failed")
	}
	db, err := loadSiteDatabase(profile)
	if err != nil {
		t.Fatal(err)
	}
	id, err := db.container(ctx)
	if err != nil {
		t.Fatal(err)
	}
	row, err := db.psql(ctx, id, "--no-align", "--tuples-only", "--command", "SELECT value FROM stream_sample").Output()
	if err != nil || strings.TrimSpace(string(row)) != "restored-by-stream" {
		t.Fatal("streaming PostgreSQL restore readback did not match")
	}
}
