package orders

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func failedQueue(t *testing.T, path, trigger string) *sql.DB {
	t.Helper()
	db := openOrders(t, path)
	if err := MigrateJobs(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO order_members VALUES ('red','alice','operator'),('blue','alice','operator');
	INSERT INTO orders VALUES ('red',1,'open'),('blue',1,'open');
	CREATE TRIGGER poison ` + trigger + ` WHEN NEW.org='red' BEGIN SELECT RAISE(ABORT,'private failure'); END`); err != nil {
		t.Fatal(err)
	}
	for _, org := range []string{"red", "blue"} {
		sendOrderRequest(t, db, "POST", "/orgs/"+org+"/orders/1/cancel", 200)
	}
	return db
}

func TestAcceptanceFailureIsolation(t *testing.T) {
	for _, tc := range []struct {
		stage, trigger string
		receipts       int
	}{
		{"receipt", "BEFORE INSERT ON cancellation_receipts", 0},
		{"ack", "BEFORE UPDATE OF delivered ON cancellation_outbox", 1},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "outbox.db")
				db := failedQueue(t, path, tc.trigger)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- RunWorker(ctx, db) }()
				synctest.Wait()
				advance := func(d time.Duration) {
					t.Helper()
					<-time.After(d)
					synctest.Wait()
					select {
					case err := <-done:
						t.Fatalf("worker exited before recovery: %v", err)
					default:
					}
				}
				advance(250 * time.Millisecond)
				checkCancellation(t, db, "red", orderSnapshot{"cancelled", 1, 1, 1, 0, tc.receipts})
				checkCancellation(t, db, "blue", orderSnapshot{"cancelled", 1, 1, 0, 0, 0})
				advance(250 * time.Millisecond)
				checkCancellation(t, db, "blue", orderSnapshot{"cancelled", 1, 1, 1, 1, 1})
				advance(10 * time.Second)
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				db = openOrders(t, path)
				if err := dispatchCancellation(t.Context(), db); err != nil {
					t.Fatal(err)
				}
				checkCancellation(t, db, "red", orderSnapshot{"cancelled", 1, 1, 3, 0, tc.receipts})
				var failures int
				var stage string
				if err := db.QueryRow("SELECT failures,stage FROM cancellation_failures WHERE org='red' AND id=1").Scan(&failures, &stage); err != nil || failures != 3 || stage != tc.stage {
					t.Fatalf("failure state: %d %s %v", failures, stage, err)
				}
			})
		})
	}
}

func TestCancellationRetryRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "retry.db")
		db := failedQueue(t, path, "BEFORE UPDATE OF delivered ON cancellation_outbox")
		ctx := t.Context()
		if err := dispatchCancellation(ctx, db); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		db = openOrders(t, path)
		if _, err := db.Exec("DROP TRIGGER poison"); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := dispatchCancellation(ctx, db); err != nil {
				t.Fatal(err)
			}
		}
		checkCancellation(t, db, "red", orderSnapshot{"cancelled", 1, 1, 1, 0, 1})
		checkCancellation(t, db, "blue", orderSnapshot{"cancelled", 1, 1, 1, 1, 1})
		<-time.After(time.Second)
		if err := dispatchCancellation(ctx, db); err != nil {
			t.Fatal(err)
		}
		checkCancellation(t, db, "red", orderSnapshot{"cancelled", 1, 1, 2, 1, 1})
		late := cancellation{org: "red", id: 1}
		if err := late.recordFailure(ctx, db, "ack", errMissingDelivery); err != nil {
			t.Fatal(err)
		}
		if err := late.deliver(ctx, db); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := db.QueryRow("SELECT count(*) FROM cancellation_failures").Scan(&count); err != nil || count != 0 {
			t.Fatal("residual failure state", err)
		}
	})
}

func TestCancellationStorageFailure(t *testing.T) {
	for _, fault := range []string{
		"DROP TABLE cancellation_receipts",
		"CREATE TRIGGER reject_failure BEFORE INSERT ON cancellation_failures BEGIN SELECT RAISE(IGNORE); END",
	} {
		db := failedQueue(t, filepath.Join(t.TempDir(), "failure.db"), "BEFORE INSERT ON cancellation_receipts")
		if _, err := db.Exec(fault); err != nil {
			t.Fatal(err)
		}
		if err := dispatchCancellation(t.Context(), db); err == nil {
			t.Fatal("storage error suppressed")
		}
	}
}

func TestCancellationIgnoredReceipt(t *testing.T) {
	db := failedQueue(t, filepath.Join(t.TempDir(), "ignored.db"), "BEFORE INSERT ON cancellation_receipts")
	if _, err := db.Exec(`DROP TRIGGER poison;
		CREATE TRIGGER skip BEFORE INSERT ON cancellation_receipts BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if err := dispatchCancellation(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	checkCancellation(t, db, "red", orderSnapshot{"cancelled", 1, 1, 1, 0, 0})
	var stage string
	if err := db.QueryRow("SELECT stage FROM cancellation_failures WHERE org='red' AND id=1").Scan(&stage); err != nil || stage != "receipt" {
		t.Fatal("missing receipt was not isolated", err)
	}
}
