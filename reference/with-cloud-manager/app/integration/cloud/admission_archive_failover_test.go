package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
	"github.com/birdordev/plumego/x/messaging/webhook"
	"github.com/jackc/pgx/v5"

	"with-cloud-manager/app/handlers/admissionarchive"
	"with-cloud-manager/internal/delivery"
)

func TestAcceptanceAdmissionArchiveDatabaseFailover(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_FAILOVER") != "1" {
		t.Skip("set CLOUD_MANAGER_TEST_FAILOVER=1 to run the PostgreSQL promotion drill")
	}
	for _, inherited := range []string{"local", "remote_write"} {
		t.Run(inherited, func(t *testing.T) {
			t.Parallel()
			exerciseArchiveFailover(t, inherited)
		})
	}
}

func exerciseArchiveFailover(t *testing.T, inherited string) {
	t.Helper()
	primary, standby, _ := newPITRClusters(t)
	source := primary.start(t)
	if err := delivery.NewAdmissionArchive(source).Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	replica := startCloudFailoverStandby(t, primary, standby, source)
	cfg, err := pgx.ParseConfig(cloudFailoverDSN(t, primary, standby))
	if err != nil {
		t.Fatal(err)
	}
	const writerName = "archive-failover-receiver"
	cfg.RuntimeParams["application_name"] = writerName
	cfg.RuntimeParams["synchronous_commit"] = inherited
	cfg.RuntimeParams["client_min_messages"] = "error"
	store := delivery.OpenAdmissionArchive(*cfg)
	t.Cleanup(func() { _ = store.Close() })
	binding := delivery.ArchiveBinding{Source: "archive-ha", Sink: "archive", Tenant: "tenant", Project: "project",
		Secret: "fixture-archive-failover-signing-secret"}
	receiver, err := admissionarchive.New(store, []delivery.ArchiveBinding{binding})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(receiver)
	t.Cleanup(server.Close)
	requireFailoverProbe(t, receiver, "/readyz", http.StatusNoContent)
	old, err := source.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })

	first := newArchiveFailoverDelivery(t, 1, binding)
	requireArchiveDelivery(t, server, binding, first, http.StatusNoContent)
	initial, err := store.Lookup(t.Context(), binding.Source, []string{first.id})
	if err != nil || len(initial) != 1 || initial[0].ConfirmedAt == nil {
		t.Fatalf("initial signed delivery has no durable receipt: %+v, %v", initial, err)
	}
	replicaStore := delivery.NewAdmissionArchive(replica)
	pitrWait(t, "synchronous standby to replay the archived receipt", func(ctx context.Context) (bool, error) {
		replicated, err := replicaStore.Lookup(ctx, binding.Source, []string{first.id})
		return reflect.DeepEqual(replicated, initial), err
	})
	// 模拟正文已同步，确认事务尚未复制的提交窗口。
	replay := newArchiveFailoverDelivery(t, 3, binding)
	prepareArchiveConfirmation(t, source, binding, replay)
	pitrWait(t, "standby to replay the receipt before the confirmation", func(ctx context.Context) (bool, error) {
		replicated, err := replicaStore.Lookup(ctx, binding.Source, []string{replay.id})
		return len(replicated) == 1 && replicated[0].ConfirmedAt == nil, err
	})

	pitrCommand(t, "pg_ctl", "-D", standby.data, "-m", "fast", "-w", "stop")
	pitrWait(t, "archive primary to lose its synchronous standby", func(ctx context.Context) (bool, error) {
		var empty bool
		err := source.QueryRowContext(ctx, "SELECT NOT EXISTS (SELECT 1 FROM pg_stat_replication)").Scan(&empty)
		return empty, err
	})
	commitLocalArchiveConfirmation(t, source, binding, replay)
	local, err := store.Lookup(t.Context(), binding.Source, []string{replay.id})
	if err != nil || len(local) != 1 || local[0].ConfirmedAt == nil {
		t.Fatalf("primary did not expose the local-only confirmation: %+v, %v", local, err)
	}
	pending := newArchiveFailoverDelivery(t, 2, binding)
	deliveries := []archiveFailoverDelivery{pending, replay}
	pendingCtx, cancelPending := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancelPending()
	type reply struct {
		id     string
		status int
		err    error
	}
	finished := make(chan reply, len(deliveries))
	beginDeliveries := func() {
		for _, d := range deliveries {
			go func() {
				status, err := d.send(pendingCtx, server, binding)
				finished <- reply{d.id, status, err}
			}()
		}
		pitrWait(t, "new receipt and confirmation replay to wait for synchronous replication", func(ctx context.Context) (bool, error) {
			select {
			case early := <-finished:
				t.Fatalf("delivery %s returned before synchronous replication: %d, %v", early.id, early.status, early.err)
			default:
			}
			var waiting int
			err := source.QueryRowContext(ctx, "SELECT count(*) FROM pg_stat_activity WHERE application_name=$1 AND wait_event='SyncRep'",
				writerName).Scan(&waiting)
			return waiting == len(deliveries), err
		})
	}
	requireRejection := func() {
		for range deliveries {
			select {
			case response := <-finished:
				if response.err != nil || response.status != http.StatusServiceUnavailable {
					t.Fatalf("old receiver did not reject delivery %s: %d, %v", response.id, response.status, response.err)
				}
			case <-pendingCtx.Done():
				t.Fatal("unconfirmed delivery did not complete after synchronization was interrupted")
			}
		}
	}
	beginDeliveries()
	var canceled int
	err = source.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE pg_cancel_backend(pid))
		FROM pg_stat_activity WHERE application_name=$1 AND wait_event='SyncRep'`, writerName).Scan(&canceled)
	if err != nil || canceled != len(deliveries) {
		t.Fatalf("could not cancel both synchronous waits: %d, %v", canceled, err)
	}
	requireRejection()

	beginDeliveries()
	disrupted := time.Now()
	pitrCommand(t, "pg_ctl", "-D", primary.data, "-m", "immediate", "-w", "stop")
	assertCloudPrimaryStopped(t, primary)
	requireRejection()
	if _, err := old.ExecContext(t.Context(), "UPDATE cmp_archived_admission_confirmations SET confirmed_at=confirmed_at"); err == nil {
		t.Fatal("an existing old-primary connection still accepted a write")
	}
	replica = standby.start(t)
	if err := delivery.NewAdmissionArchive(replica).Ready(t.Context()); err == nil {
		t.Fatal("unpromoted standby reported writable readiness")
	}
	requireFailoverProbe(t, receiver, "/readyz", http.StatusServiceUnavailable)
	pitrCommand(t, "pg_ctl", "-D", standby.data, "-w", "-t", "20", "promote")
	pitrWait(t, "same archive receiver to reconnect after promotion", func(ctx context.Context) (bool, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/readyz", nil)
		if err != nil {
			return false, err
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			return false, err
		}
		return resp.StatusCode == http.StatusNoContent, resp.Body.Close()
	})
	recovery := time.Since(disrupted)
	assertCloudPrimaryStopped(t, primary)
	after, err := store.Lookup(t.Context(), binding.Source, []string{first.id, pending.id})
	if err != nil || !reflect.DeepEqual(initial, after) {
		t.Fatalf("promotion lost confirmed evidence or included the unreplicated delivery: %+v, %v", after, err)
	}
	unconfirmed, err := store.Lookup(t.Context(), binding.Source, []string{replay.id})
	if err != nil || len(unconfirmed) != 1 || unconfirmed[0].ConfirmedAt != nil ||
		!unconfirmed[0].ReceivedAt.Equal(local[0].ReceivedAt) || unconfirmed[0].BodySHA256 != local[0].BodySHA256 {
		t.Fatalf("promotion did not preserve the replay body without the unsynced confirmation: %+v, %v", unconfirmed, err)
	}
	requireArchiveDelivery(t, server, binding, first, http.StatusNoContent)
	replayed, err := store.Lookup(t.Context(), binding.Source, []string{first.id})
	if err != nil || !reflect.DeepEqual(initial, replayed) {
		t.Fatalf("replay changed previously confirmed evidence: %+v, %v", replayed, err)
	}
	for _, d := range deliveries {
		requireArchiveDelivery(t, server, binding, d, http.StatusNoContent)
		retried, err := store.Lookup(t.Context(), binding.Source, []string{d.id})
		if err != nil || len(retried) != 1 || retried[0].ConfirmedAt == nil || !retried[0].ConfirmedAt.After(disrupted) {
			t.Fatalf("delivery %s did not receive a new confirmation on retry: %+v, %v", d.id, retried, err)
		}
	}
	t.Logf("archive database failover: inherited=%s, confirmed lost=0, unreplicated acknowledgements=0, reconnect=%s", inherited, recovery.Round(time.Millisecond))
}

type archiveFailoverDelivery struct {
	id, deliveryID string
	acceptedAt     time.Time
	body           []byte
}

func newArchiveFailoverDelivery(t *testing.T, sequence int, binding delivery.ArchiveBinding) archiveFailoverDelivery {
	t.Helper()
	at := time.Now().UTC().Truncate(time.Microsecond)
	id, deliveryID := fmt.Sprintf("admission-%d", sequence), fmt.Sprintf("00000000-0000-4000-8000-%012d", sequence)
	event := delivery.AdmissionEvent{DeliveryID: deliveryID, Sequence: strconv.Itoa(sequence), SchemaVersion: 1, Type: delivery.AdmissionTopic,
		OccurredAt: at, AcceptedAt: at, Tenant: binding.Tenant, Project: binding.Project, OperationID: id, AdmissionID: "cmp-op-admission-v1:" + id,
		Account: "account", Region: "region", ResourceKind: "instance", Action: "start", Status: "queued"}
	body, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	return archiveFailoverDelivery{id, deliveryID, at, body}
}

func prepareArchiveConfirmation(t *testing.T, db *sql.DB, binding delivery.ArchiveBinding, d archiveFailoverDelivery) {
	t.Helper()
	ctx := t.Context()
	digest := sha256.Sum256(d.body)
	err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_archived_admissions
			(source_id,operation_id,delivery_id,accepted_at,body_hash,body) VALUES ($1,$2,$3,$4,$5,$6)`,
			binding.Source, d.id, d.deliveryID, d.acceptedAt, digest[:], d.body); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO cmp_archived_admission_confirmations
			(source_id,operation_id) VALUES ($1,$2)`, binding.Source, d.id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func commitLocalArchiveConfirmation(t *testing.T, db *sql.DB, binding delivery.ArchiveBinding, d archiveFailoverDelivery) {
	t.Helper()
	ctx := t.Context()
	err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SET LOCAL synchronous_commit=local"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE cmp_archived_admission_confirmations SET confirmed_at=clock_timestamp()
			WHERE (source_id,operation_id)=($1,$2)`, binding.Source, d.id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (d archiveFailoverDelivery) send(ctx context.Context, server *httptest.Server, binding delivery.ArchiveBinding) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/events", bytes.NewReader(d.body))
	if err != nil {
		return 0, err
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Webhook-Id", binding.Sink)
	req.Header.Set("X-Webhook-Event", delivery.AdmissionTopic)
	req.Header.Set("X-Webhook-Delivery", d.deliveryID)
	req.Header.Set("X-Webhook-Timestamp", timestamp)
	req.Header.Set("X-Webhook-Signature", "v1="+webhook.SignV1(binding.Secret, timestamp, d.body))
	resp, err := server.Client().Do(req)
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, resp.Body.Close()
}

func requireArchiveDelivery(t *testing.T, server *httptest.Server, binding delivery.ArchiveBinding, d archiveFailoverDelivery, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	status, err := d.send(ctx, server, binding)
	if status != want || err != nil {
		t.Fatalf("archive delivery returned %d, want %d: %v", status, want, err)
	}
}
