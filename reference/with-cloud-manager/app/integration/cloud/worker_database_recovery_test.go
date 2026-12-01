package cloudtest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePriorityCloudWorkerDatabaseRecovery(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			db := dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
				t.Fatal(err)
			}
			fixture := target.fixture()
			seedPowerDrillData(t, db, fixture, target.parked)
			accepted := submitPITRPower(t, pitrAPI(t, db), fixture, "start", "worker-database-recovery")
			installWorkerDatabaseFaults(t, db)
			remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fixture.serve(t, w, r)
			}))
			defer remote.Close()
			endpoint, err := url.Parse(remote.URL)
			if err != nil {
				t.Fatal(err)
			}
			workerDB, fault := workerDBWithLostCommitReply(t, db)
			upstream := cloudFixtureTransport{endpoint, remote.Client().Transport}
			armReceipt := sync.OnceFunc(func() { fault.armed.Store(true) })
			var receiptReplyLost atomic.Bool
			armConfirmation := sync.OnceFunc(func() {
				receiptReplyLost.Store(fault.replyLost.Swap(false))
				fault.armed.Store(true)
			})
			stop := startPITRWorker(t, workerDB, pitrWorkerProfile(t, fixture), "dispatch", pitrPowerTransport(func(r *http.Request) (*http.Response, error) {
				afterDispatch := fixture.writes.Load() != 0
				response, err := upstream.RoundTrip(r)
				if err == nil {
					switch {
					case afterDispatch:
						armConfirmation()
					case fixture.writes.Load() != 0:
						armReceipt()
					}
				}
				return response, err
			}))
			defer stop()
			waitPITRDone(t, db, accepted.ID)
			var status, receipt string
			var attempts, applying, observing, succeeded int
			var faultsInjected bool
			err = db.QueryRowContext(t.Context(), `SELECT o.status,o.provider_request_id,q.attempts,
				count(*) FILTER (WHERE e.status='applying'),count(*) FILTER (WHERE e.status='observing'),
				count(*) FILTER (WHERE e.status='succeeded'),
				(SELECT is_called FROM fixture_claim) AND (SELECT is_called FROM fixture_receipt) AND (SELECT is_called FROM fixture_ack)
				AND (SELECT is_called FROM fixture_confirmation) AND (SELECT is_called FROM fixture_dispatch)
				FROM cmp_instance_operations o JOIN cmp_operation_tasks q ON q.id=o.operation_id
				JOIN cmp_instance_operation_events e USING (operation_id)
				WHERE o.operation_id=$1 GROUP BY o.status,o.provider_request_id,q.attempts`, accepted.ID).
				Scan(&status, &receipt, &attempts, &applying, &observing, &succeeded, &faultsInjected)
			if err != nil || status != "succeeded" || receipt != "fixture-power-receipt" || attempts != 2 ||
				applying != 1 || observing != 1 || succeeded != 1 || !faultsInjected || !receiptReplyLost.Load() || !fault.replyLost.Load() || fixture.writes.Load() != 1 {
				t.Fatalf("unexpected recovery ledger: status=%q receipt=%q attempts=%d applying=%d observing=%d succeeded=%d faults=%t lost_receipt_commit=%t lost_confirmation_commit=%t writes=%d error=%v",
					status, receipt, attempts, applying, observing, succeeded, faultsInjected, receiptReplyLost.Load(), fault.replyLost.Load(), fixture.writes.Load(), err)
			}
		})
	}
}

func TestAcceptanceWorkerDoesNotSendAfterDispatchCommitReplyLoss(t *testing.T) {
	db := dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	target := priorityRolloutTargets()[0]
	fixture := target.fixture()
	seedPowerDrillData(t, db, fixture, target.parked)
	accepted := submitPITRPower(t, pitrAPI(t, db), fixture, "start", "dispatch-commit-reply-loss")
	workerDB, fault := workerDBWithLostCommitReply(t, db)
	fixture.beforeRead = func(context.Context) error {
		fault.armed.Store(true)
		return nil
	}
	fixture.revokeOnRead.Store(true)
	dispatchStepFinished := make(chan struct{})
	fault.afterLostCommit = sync.OnceFunc(func() { close(dispatchStepFinished) })
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	defer remote.Close()
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	profile := pitrWorkerProfile(t, fixture)
	stop := startPITRWorker(t, workerDB, profile, "dispatch", transport)
	defer stop()
	pitrWait(t, "worker to leave the dispatch step", func(context.Context) (bool, error) {
		select {
		case <-dispatchStepFinished:
			return true, nil
		default:
			return false, nil
		}
	})
	stop()
	assertPITREvidence(t, db, accepted.ID, "applying", "leased", false)
	if fixture.writes.Load() != 0 {
		t.Fatal("worker sent a request after losing the dispatch commit reply")
	}

	fixture.running.Store(true)
	pitrExec(t, db, "UPDATE cmp_operation_tasks SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1", accepted.ID)
	stopReadback := startPITRWorker(t, db, profile, "observe-only", transport)
	defer stopReadback()
	waitPITRDone(t, db, accepted.ID)
	if fixture.writes.Load() != 0 {
		t.Fatal("lease takeover sent another provider request")
	}
	assertPITRProjection(t, db, fixture, "running")
}

func TestAcceptanceWorkerClaimCancellation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cancel    bool
		wantError error
	}{
		{name: "canceled", cancel: true},
		{name: "active", wantError: sql.ErrTxDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
				t.Fatal(err)
			}
			target := priorityRolloutTargets()[0]
			fixture := target.fixture()
			seedPowerDrillData(t, db, fixture, target.parked)
			op := submitPITRPower(t, pitrAPI(t, db), fixture, "start", "claim-cancellation")
			workerDB, fault := workerDBWithLostCommitReply(t, db)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fault.interruptCommit = func() {
				if tc.cancel {
					cancel()
				}
			}
			err := operations.NewStore(workerDB).RunWorker(ctx, func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error) {
				t.Fatal("rolled-back claim reached the provider connector")
				return nil, nil
			})
			if !errors.Is(err, tc.wantError) {
				t.Errorf("worker claim returned %v, want %v", err, tc.wantError)
			}
			var status string
			var attempts int
			err = db.QueryRowContext(t.Context(), `SELECT status,attempts FROM cmp_operation_tasks WHERE id=$1`, op.ID).Scan(&status, &attempts)
			if err != nil || status != "queued" || attempts != 0 {
				t.Fatalf("rolled-back claim: status=%q attempts=%d error=%v", status, attempts, err)
			}
		})
	}
}

func workerDBWithLostCommitReply(t *testing.T, db *sql.DB) (*sql.DB, *commitReplyFault) {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	config, err := pgx.ParseConfig(os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal("invalid PostgreSQL test configuration")
	}
	config.RuntimeParams["search_path"] = schema
	fault := &commitReplyFault{Connector: stdlib.GetConnector(*config)}
	workerDB := sql.OpenDB(fault)
	t.Cleanup(func() {
		if err := workerDB.Close(); err != nil {
			t.Error(err)
		}
	})
	return workerDB, fault
}

type commitReplyFault struct {
	driver.Connector
	interruptCommit  func()
	afterLostCommit  func()
	onReplyLoss      func()
	afterQuery       func(string)
	armed, replyLost atomic.Bool
}

func (f *commitReplyFault) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := f.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &commitReplyFaultConn{workerTestConn: conn.(workerTestConn), fault: f}, nil
}

type workerTestConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ExecerContext
	driver.QueryerContext
	driver.NamedValueChecker
}

type commitReplyFaultConn struct {
	workerTestConn
	fault *commitReplyFault
}

func (c *commitReplyFaultConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.fault.afterLostCommit != nil && query == "SELECT clock_timestamp()" && c.fault.replyLost.Load() {
		c.fault.afterLostCommit()
	}
	rows, err := c.workerTestConn.QueryContext(ctx, query, args)
	if err == nil && c.fault.afterQuery != nil {
		c.fault.afterQuery(query)
	}
	return rows, err
}

func (c *commitReplyFaultConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.workerTestConn.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &commitReplyFaultTx{Tx: tx, fault: c.fault}, nil
}

type commitReplyFaultTx struct {
	driver.Tx
	fault *commitReplyFault
}

func (tx *commitReplyFaultTx) Commit() error {
	if interrupt := tx.fault.interruptCommit; interrupt != nil {
		if err := tx.Rollback(); err != nil {
			return err
		}
		interrupt()
		return sql.ErrTxDone
	}
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	if tx.fault.armed.Swap(false) {
		tx.fault.replyLost.Store(true)
		if tx.fault.onReplyLoss != nil {
			tx.fault.onReplyLoss()
		}
		return io.ErrUnexpectedEOF
	}
	return nil
}

func installWorkerDatabaseFaults(t *testing.T, db *sql.DB) {
	t.Helper()
	pitrExec(t, db, `CREATE SEQUENCE fixture_claim;
		CREATE SEQUENCE fixture_dispatch;
		CREATE SEQUENCE fixture_receipt;
		CREATE SEQUENCE fixture_confirmation;
		CREATE SEQUENCE fixture_ack;
		CREATE FUNCTION fixture_fail_worker_queue() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.status='leased' AND OLD.status='queued' AND NOT (SELECT is_called FROM fixture_claim) THEN
				PERFORM nextval('fixture_claim');
				RAISE EXCEPTION 'fixture worker claim promotion window' USING ERRCODE='25006';
			END IF;
			IF NEW.status='done' AND OLD.status='leased' AND NOT (SELECT is_called FROM fixture_ack) THEN
				PERFORM nextval('fixture_ack');
				RAISE EXCEPTION 'fixture worker ack conflict' USING ERRCODE='40P01';
			END IF;
			RETURN NEW;
		END $$;
		CREATE FUNCTION fixture_fail_worker_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF OLD.status='applying' AND NEW.status='observing' AND NOT (SELECT is_called FROM fixture_receipt) THEN
				PERFORM nextval('fixture_receipt');
				RAISE EXCEPTION 'fixture worker receipt conflict' USING ERRCODE='40001';
			END IF;
			IF NEW.outcome_reason='desired_state_observed' AND NOT (SELECT is_called FROM fixture_confirmation) THEN
				PERFORM nextval('fixture_confirmation');
				RAISE EXCEPTION 'fixture worker power confirmation conflict' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_worker_queue BEFORE UPDATE ON cmp_operation_tasks
			FOR EACH ROW EXECUTE FUNCTION fixture_fail_worker_queue();
		CREATE TRIGGER fixture_worker_receipt BEFORE UPDATE ON cmp_instance_operations
			FOR EACH ROW EXECUTE FUNCTION fixture_fail_worker_receipt();
		CREATE FUNCTION fixture_fail_worker_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NOT (SELECT is_called FROM fixture_dispatch) THEN
				PERFORM nextval('fixture_dispatch');
				RAISE EXCEPTION 'fixture worker dispatch commit conflict' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE CONSTRAINT TRIGGER fixture_worker_dispatch AFTER INSERT ON cmp_instance_operation_events
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.status='applying')
			EXECUTE FUNCTION fixture_fail_worker_dispatch();`)
}
