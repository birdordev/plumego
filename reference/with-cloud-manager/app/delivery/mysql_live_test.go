package delivery

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestLiveMySQLRecovery(t *testing.T) {
	profile := os.Getenv("CMP_TEST_MYSQL_RECOVERY")
	if profile == "" {
		t.Skip("requires a disposable empty LNMP database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	plan, err := PlanMySQLRestore(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	if ready, dispatched := RestoreMySQL(ctx, profile, plan, true, nil); ready || dispatched {
		t.Fatal("unauthorized restore made progress")
	}
	if ready, dispatched := RestoreMySQL(ctx, profile, plan, true, func(context.Context) error { return nil }); !ready || !dispatched {
		t.Fatal("approved restore failed")
	}
	if ready, dispatched := RestoreMySQL(ctx, profile, plan, false, nil); !ready || dispatched {
		t.Fatal("read-only receipt reconciliation failed")
	}
	db, err := loadDatabaseTemplate(profile, "lnmp")
	if err != nil {
		t.Fatal(err)
	}
	id, err := db.container(ctx)
	if err != nil {
		t.Fatal(err)
	}
	value, err := db.mysqlQuery(ctx, id, "SELECT x FROM delivery_fixture")
	if err != nil || value != "121" {
		t.Fatalf("restored application table differs: %v", err)
	}
	if _, err := PlanMySQLRestore(ctx, profile); err == nil {
		t.Fatal("nonempty database accepted for restoration")
	}
}
