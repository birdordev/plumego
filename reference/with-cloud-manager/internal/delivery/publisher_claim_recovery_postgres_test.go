package delivery

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"with-cloud-manager/migrations"
)

func TestAcceptancePublisherResumesCommittedClaim(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		lane         PublisherLane
	}{
		{name: "live", lane: PublisherLive},
		{name: "backfill", lane: PublisherBackfill},
		{name: "disabled-receiver", lane: PublisherLive, change: `UPDATE cmp_operation_event_sinks SET enabled=false WHERE sink_id='recovery'`},
		{name: "replaced-turn", lane: PublisherBackfill, change: `UPDATE cmp_event_receiver_turns SET lease_token='replacement'
			WHERE sink_id='recovery' AND is_terminal_backfill`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), openDeliveryTestDB(t)
			seedReceiverTurns(t, db)
			if err := MigrateDeliveryLaneIndex(ctx, db); err != nil {
				t.Fatal(err)
			}
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			var sends atomic.Int32
			var id string
			var body []byte
			expectedReady := make(chan struct{})
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				<-expectedReady
				sends.Add(1)
				raw, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(raw, body) || r.Header.Get("X-Webhook-Delivery") != id || r.Header.Get("X-Webhook-Attempt") != "1" {
					t.Error("unexpected recovered delivery identity, body, or attempt")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			destination, err := NewDestination(Config{ID: "recovery", Tenant: "tenant", Project: "project", Endpoint: server.URL,
				Secret: "fixture-event-recovery-signing-secret"})
			if err != nil {
				t.Fatal(err)
			}
			if err := NewStore(db).Register(ctx, destination); err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO cmp_instance_operations (operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,
				region,action,status,idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision)
				SELECT 'recovery','tenant','project','operator',scope_id,'vm',account_id,region,'start','succeeded','recovery',
					decode(repeat('00',32),'hex'),1,1,1 FROM cmp_inventory_scopes;
				INSERT INTO cmp_instance_operation_events (operation_id,status) VALUES ('recovery','succeeded')`)
			if err := db.QueryRowContext(ctx, `UPDATE cmp_operation_event_outbox SET is_terminal_backfill=$1
				WHERE sink_id='recovery' RETURNING public_id::text,body`, tc.lane == PublisherBackfill).Scan(&id, &body); err != nil {
				t.Fatal(err)
			}
			close(expectedReady)
			publisherDB, fault := openPublisherClaimFaultDB(t, db)
			fault.afterCommit = func() {
				var active bool
				err := db.QueryRowContext(ctx, `SELECT attempts=1 AND o.lease_until>clock_timestamp() AND o.lease_token=turn.lease_token
					FROM cmp_operation_event_outbox AS o JOIN cmp_event_receiver_turns AS turn USING (sink_id,is_terminal_backfill)
					WHERE o.sink_id='recovery'`).Scan(&active)
				if err != nil || !active || sends.Load() != 0 {
					t.Errorf("reply loss did not follow a committed claim: active=%t sends=%d err=%v", active, sends.Load(), err)
				}
				if tc.change != "" {
					if _, err := db.ExecContext(ctx, tc.change); err != nil {
						t.Error(err)
					}
				}
			}
			publisher, err := NewPublisher(ctx, NewStore(publisherDB), []Destination{destination}, server.Client())
			if err != nil {
				t.Fatal(err)
			}
			worked, err := publisher.step(ctx, tc.lane)
			if !fault.lost.Load() {
				t.Fatal("publisher did not encounter a lost claim commit reply")
			}
			if tc.change != "" {
				if worked || !errors.Is(err, io.ErrUnexpectedEOF) || sends.Load() != 0 {
					t.Fatalf("invalidated claim reached the receiver: worked=%t sends=%d err=%v", worked, sends.Load(), err)
				}
				return
			}
			if !worked || err != nil || sends.Load() != 1 {
				t.Fatalf("recovered claim did not send once: worked=%t sends=%d err=%v", worked, sends.Load(), err)
			}
			var settled bool
			err = db.QueryRowContext(ctx, `SELECT o.delivered_at IS NOT NULL AND o.attempts=1 AND o.http_status=204
				AND o.lease_token IS NULL AND turn.lease_token IS NULL
				FROM cmp_operation_event_outbox AS o JOIN cmp_event_receiver_turns AS turn USING (sink_id,is_terminal_backfill)
				WHERE (o.sink_id,o.public_id)=('recovery',$1::uuid)`, id).Scan(&settled)
			if err != nil || !settled {
				t.Fatalf("recovered delivery did not settle its original lease: %v", err)
			}
		})
	}
}

func openPublisherClaimFaultDB(t *testing.T, db *sql.DB) (*sql.DB, *publisherClaimFault) {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(t.Context(), `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	config, err := pgx.ParseConfig(os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal("invalid PostgreSQL test configuration")
	}
	config.RuntimeParams["search_path"] = schema
	fault := &publisherClaimFault{Connector: stdlib.GetConnector(*config)}
	publisherDB := sql.OpenDB(fault)
	t.Cleanup(func() {
		if err := publisherDB.Close(); err != nil {
			t.Error(err)
		}
	})
	return publisherDB, fault
}

type publisherClaimFault struct {
	driver.Connector
	afterCommit func()
	lost        atomic.Bool
}

func (f *publisherClaimFault) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := f.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &publisherFaultConn{publisherConn: conn.(publisherConn), fault: f}, nil
}

type publisherConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.QueryerContext
	driver.NamedValueChecker
}

type publisherFaultConn struct {
	publisherConn
	fault *publisherClaimFault
	inTx  bool
}

func (c *publisherFaultConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.publisherConn.QueryContext(ctx, query, args)
	if err != nil || c.inTx || query != migrations.EventDeliveryClaim() {
		return rows, err
	}
	return publisherFaultRows{Rows: rows, fault: c.fault}, nil
}

func (c *publisherFaultConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.publisherConn.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	c.inTx = true
	return publisherFaultTx{Tx: tx, conn: c}, nil
}

type publisherFaultRows struct {
	driver.Rows
	fault *publisherClaimFault
}

func (r publisherFaultRows) Close() error { return r.fault.dropReply(r.Rows.Close()) }

type publisherFaultTx struct {
	driver.Tx
	conn *publisherFaultConn
}

func (tx publisherFaultTx) Commit() error {
	tx.conn.inTx = false
	return tx.conn.fault.dropReply(tx.Tx.Commit())
}

func (tx publisherFaultTx) Rollback() error {
	tx.conn.inTx = false
	return tx.Tx.Rollback()
}

func (f *publisherClaimFault) dropReply(err error) error {
	if err != nil {
		return err
	}
	if f.lost.CompareAndSwap(false, true) {
		f.afterCommit()
		return io.ErrUnexpectedEOF
	}
	return nil
}
