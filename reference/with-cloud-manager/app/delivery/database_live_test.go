package delivery

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveSiteDatabase(t *testing.T) {
	source, target := os.Getenv("CMP_TEST_DELIVERY_DB_SOURCE"), os.Getenv("CMP_TEST_DELIVERY_DB_TARGET")
	if source == "" || target == "" {
		t.Skip("delivery database fixtures are unset")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	sourceDB, err := loadSiteDatabase(source)
	if err != nil {
		t.Fatal(err)
	}
	sourceID, err := sourceDB.container(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sourceDB.psql(ctx, sourceID, "--command", "CREATE TABLE delivery_fixture (value text); INSERT INTO delivery_fixture VALUES ('verified');").Run() != nil {
		t.Fatal("seed PostgreSQL fixture")
	}
	snap, err := BackupDatabase(ctx, source)
	if err != nil || snap.Bytes == 0 {
		t.Fatalf("backup failed: %v", err)
	}
	if _, err := PlanDatabaseRestore(ctx, source); err == nil {
		t.Fatal("in-place restore accepted")
	}
	intent, err := PlanDatabaseRestore(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if ready, dispatched := RestoreDatabase(ctx, target, intent, true, nil); ready || dispatched {
		t.Fatal("restore accepted without authorization")
	}
	authorize := func(context.Context) error { return nil }
	if ready, dispatched := RestoreDatabase(ctx, target, intent, true, authorize); !ready || !dispatched {
		t.Fatal("approved restore did not verify its committed receipt")
	}
	if ready, dispatched := RestoreDatabase(ctx, target, intent, false, nil); !ready || dispatched {
		t.Fatal("restore did not reconcile without write access")
	}
	targetDB, err := loadSiteDatabase(target)
	if err != nil {
		t.Fatal(err)
	}
	targetID, err := targetDB.container(ctx)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := targetDB.psql(ctx, targetID, "--no-align", "--tuples-only", "--command", "SELECT value FROM delivery_fixture").Output()
	if err != nil || strings.TrimSpace(string(actual)) != "verified" {
		t.Fatal("recovered data does not match source")
	}
	if _, err := PlanDatabaseRestore(ctx, target); err == nil {
		t.Fatal("populated target accepted")
	}
	path := filepath.Join(targetDB.profile.BackupRoot, snap.ID, "database.sql")
	if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if ready, dispatched := RestoreDatabase(ctx, target, intent, true, authorize); ready || dispatched {
		t.Fatal("corrupt snapshot accepted")
	}
}
