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
	pitrExec(t, source, `CREATE ROLE archive_receiver LOGIN;
		CREATE ROLE archive_witness LOGIN;
		GRANT USAGE ON SCHEMA public TO archive_receiver, archive_witness;
		GRANT SELECT ON cmp_migrations TO archive_receiver;
		GRANT SELECT, INSERT ON cmp_archived_admissions, cmp_archived_admission_confirmations TO archive_receiver;
		GRANT SELECT ON cmp_archived_admissions, cmp_archived_admission_confirmations TO archive_witness;
		GRANT UPDATE (confirmed_at, standby_verified_at) ON cmp_archived_admission_confirmations TO archive_receiver`)
	replica := startCloudFailoverStandby(t, primary, standby, source)
	cfg, err := pgx.ParseConfig(cloudFailoverDSN(t, primary, standby))
	if err != nil {
		t.Fatal(err)
	}
	const writerName = "archive-failover-receiver"
	cfg.User = "archive_receiver"
	cfg.RuntimeParams["application_name"] = writerName
	cfg.RuntimeParams["synchronous_commit"] = inherited
	cfg.RuntimeParams["client_min_messages"] = "error"
	witnessConfig := cfg.Copy()
	witnessConfig.User = "archive_witness"
	witnessConfig.RuntimeParams["application_name"] = "archive-failover-witness"
	store := delivery.OpenAdmissionArchive(*cfg, witnessConfig)
	t.Cleanup(func() { _ = store.Close() })
	binding := delivery.ArchiveBinding{Source: "archive-ha", Sink: "archive", Tenant: "tenant", Project: "project",
		Secret: "fixture-archive-failover-signing-secret"}
	receiver, err := admissionarchive.New(store, []delivery.ArchiveBinding{binding})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(receiver)
	t.Cleanup(server.Close)
	waitArchiveReady(t, server)
	old, err := source.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })

	first := newArchiveFailoverDelivery(t, 1, binding)
	requireArchiveDelivery(t, server, binding, first, http.StatusNoContent)
	initial, err := store.Lookup(t.Context(), binding.Source, []string{first.id})
	if err != nil || len(initial) != 1 || initial[0].ConfirmedAt == nil || initial[0].StandbyVerifiedAt == nil {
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
	setArchiveSyncNames(t, source, "")
	requireRejection()
	requireFailoverProbe(t, receiver, "/readyz", http.StatusServiceUnavailable)
	setArchiveSyncNames(t, source, "FIRST 1 ("+failoverStandbyName+")")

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
	pitrWait(t, "promoted archive writer to become writable", func(ctx context.Context) (bool, error) {
		var writable bool
		err := replica.QueryRowContext(ctx, "SELECT NOT pg_is_in_recovery()").Scan(&writable)
		return writable, err
	})
	assertCloudPrimaryStopped(t, primary)
	requireFailoverProbe(t, receiver, "/healthz", http.StatusNoContent)
	requireFailoverProbe(t, receiver, "/readyz", http.StatusServiceUnavailable)
	refused := newArchiveFailoverDelivery(t, 4, binding)
	requireArchiveDelivery(t, server, binding, refused, http.StatusServiceUnavailable)
	requireArchiveDelivery(t, server, binding, first, http.StatusServiceUnavailable)
	missing, err := store.Lookup(t.Context(), binding.Source, []string{refused.id})
	if err != nil || len(missing) != 0 {
		t.Fatalf("unprotected writer stored a refused delivery: %+v, %v", missing, err)
	}
	after, err := store.Lookup(t.Context(), binding.Source, []string{first.id, pending.id})
	if err != nil || !reflect.DeepEqual(initial, after) {
		t.Fatalf("promotion lost confirmed evidence or included the unreplicated delivery: %+v, %v", after, err)
	}
	unconfirmed, err := store.Lookup(t.Context(), binding.Source, []string{replay.id})
	if err != nil || len(unconfirmed) != 1 || unconfirmed[0].ConfirmedAt != nil ||
		!unconfirmed[0].ReceivedAt.Equal(local[0].ReceivedAt) || unconfirmed[0].BodySHA256 != local[0].BodySHA256 {
		t.Fatalf("promotion did not preserve the replay body without the unsynced confirmation: %+v, %v", unconfirmed, err)
	}
	// 在旧节点端点使用新目录重建备库，旧数据目录继续隔离。
	replacement := pitrCluster{data: primary.data + "-replacement", socket: primary.socket}
	replacementDB := startCloudFailoverStandby(t, standby, replacement, replica)
	waitArchiveReady(t, server)
	recovery := time.Since(disrupted)

	requireArchiveDelivery(t, server, binding, first, http.StatusNoContent)
	replayed, err := store.Lookup(t.Context(), binding.Source, []string{first.id})
	if err != nil || !reflect.DeepEqual(initial, replayed) {
		t.Fatalf("replay changed previously confirmed evidence: %+v, %v", replayed, err)
	}
	for _, d := range []archiveFailoverDelivery{pending, replay, refused} {
		requireArchiveDelivery(t, server, binding, d, http.StatusNoContent)
		retried, err := store.Lookup(t.Context(), binding.Source, []string{d.id})
		if err != nil || len(retried) != 1 || retried[0].ConfirmedAt == nil || !retried[0].ConfirmedAt.After(disrupted) {
			t.Fatalf("delivery %s did not receive a new confirmation on retry: %+v, %v", d.id, retried, err)
		}
	}
	ids := []string{first.id, pending.id, replay.id, refused.id}
	confirmed, err := store.Lookup(t.Context(), binding.Source, ids)
	if err != nil || len(confirmed) != len(ids) {
		t.Fatalf("replacement cycle did not confirm each receipt: %+v, %v", confirmed, err)
	}
	replacementStore := delivery.NewAdmissionArchive(replacementDB)
	pitrWait(t, "replacement standby to replay all confirmed receipts", func(ctx context.Context) (bool, error) {
		observed, err := replacementStore.Lookup(ctx, binding.Source, ids)
		return reflect.DeepEqual(confirmed, observed), err
	})
	t.Logf("archive database failover: inherited=%s, confirmed lost=0, unreplicated acknowledgements=0, protected readiness=%s",
		inherited, recovery.Round(time.Millisecond))
	if inherited == "local" {
		exerciseStaleArchiveWitness(t, *cfg, standby, replica, binding)
	}
}

func waitArchiveReady(t *testing.T, server *httptest.Server) {
	t.Helper()
	pitrWait(t, "archive writer and standby witness to be ready", func(ctx context.Context) (bool, error) {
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
}

func exerciseStaleArchiveWitness(t *testing.T, writer pgx.ConnConfig, promoted pitrCluster, primaryDB *sql.DB, binding delivery.ArchiveBinding) {
	t.Helper()
	observer := pitrCluster{data: promoted.data + "-observer", socket: promoted.socket + "-observer"}
	if err := os.Mkdir(observer.socket, 0700); err != nil {
		t.Fatal(err)
	}
	observerDB := startCloudFailoverReplica(t, promoted, observer, "archive-observer")
	witness, err := pgx.ParseConfig(observer.dsn())
	if err != nil {
		t.Fatal(err)
	}
	witness.User = "archive_witness"
	store := delivery.OpenAdmissionArchive(writer, witness)
	t.Cleanup(func() { _ = store.Close() })
	receiver, err := admissionarchive.New(store, []delivery.ArchiveBinding{binding})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(receiver)
	t.Cleanup(server.Close)
	waitArchiveReady(t, server)
	pauseArchiveWitness(t, observerDB)
	newDelivery := newArchiveFailoverDelivery(t, 5, binding)
	requireArchiveDelivery(t, server, binding, newDelivery, http.StatusServiceUnavailable)
	ids := []string{newDelivery.id}
	committed, err := store.Lookup(t.Context(), binding.Source, ids)
	if err != nil || len(committed) != 1 || committed[0].ConfirmedAt != nil {
		t.Fatalf("writer did not preserve the body without a confirmation: %+v, %v", committed, err)
	}
	witnessStore := delivery.NewAdmissionArchive(observerDB)
	missing, err := witnessStore.Lookup(t.Context(), binding.Source, ids)
	if err != nil || len(missing) != 0 {
		t.Fatalf("paused witness unexpectedly saw the receipt: %+v, %v", missing, err)
	}
	pitrExec(t, observerDB, "SELECT pg_wal_replay_resume()")
	pitrWait(t, "archive witness to replay the committed receipt", func(ctx context.Context) (bool, error) {
		observed, err := witnessStore.Lookup(ctx, binding.Source, ids)
		return reflect.DeepEqual(committed, observed), err
	})
	pitrWait(t, "archive retry to receive independent confirmation", func(ctx context.Context) (bool, error) {
		status, err := newDelivery.send(ctx, server, binding)
		if err == nil && status != http.StatusNoContent && status != http.StatusServiceUnavailable {
			t.Fatalf("unexpected receipt status after witness catch-up: %d", status)
		}
		return status == http.StatusNoContent, err
	})
	retried, err := store.Lookup(t.Context(), binding.Source, ids)
	if err != nil || len(retried) != 1 || retried[0].ConfirmedAt == nil ||
		!retried[0].ReceivedAt.Equal(committed[0].ReceivedAt) || retried[0].BodySHA256 != committed[0].BodySHA256 {
		t.Fatalf("retry after witness catch-up did not confirm the original body: %+v, %v", retried, err)
	}
	pending := newArchiveFailoverDelivery(t, 6, binding)
	prepareArchiveConfirmation(t, primaryDB, binding, pending)
	pendingIDs := []string{pending.id}
	pitrWait(t, "witness to see the prepared body without its confirmation", func(ctx context.Context) (bool, error) {
		rows, err := witnessStore.Lookup(ctx, binding.Source, pendingIDs)
		return len(rows) == 1 && rows[0].ConfirmedAt == nil, err
	})
	pauseArchiveWitness(t, observerDB)
	requireArchiveDelivery(t, server, binding, pending, http.StatusServiceUnavailable)
	requireArchiveDelivery(t, server, binding, pending, http.StatusServiceUnavailable)
	received, err := store.Lookup(t.Context(), binding.Source, pendingIDs)
	if err != nil || len(received) != 1 || received[0].ConfirmedAt == nil || received[0].StandbyVerifiedAt != nil {
		t.Fatalf("writer did not preserve its confirmation for retry: %+v, %v", received, err)
	}
	cutoff := time.Now()
	pitrExec(t, observerDB, "SELECT pg_wal_replay_resume()")
	pitrWait(t, "witness to see the original confirmation", func(ctx context.Context) (bool, error) {
		observed, err := witnessStore.Lookup(ctx, binding.Source, pendingIDs)
		return reflect.DeepEqual(received, observed), err
	})
	requireArchiveDelivery(t, server, binding, pending, http.StatusNoContent)
	preserved, err := store.Lookup(t.Context(), binding.Source, pendingIDs)
	if err != nil || len(preserved) != 1 || preserved[0].StandbyVerifiedAt == nil || !preserved[0].StandbyVerifiedAt.After(cutoff) {
		t.Fatalf("catch-up did not produce independent evidence after the cutoff: %+v, %v", preserved, err)
	}
	received[0].StandbyVerifiedAt = preserved[0].StandbyVerifiedAt
	if !reflect.DeepEqual(received, preserved) {
		t.Fatalf("retry with independent evidence changed the original confirmation: %+v, %v", preserved, err)
	}
	requireArchiveDelivery(t, server, binding, pending, http.StatusNoContent)
	replayed, err := store.Lookup(t.Context(), binding.Source, pendingIDs)
	if err != nil || !reflect.DeepEqual(preserved, replayed) {
		t.Fatalf("replay changed the archived evidence: %+v, %v", replayed, err)
	}
	exported, err := store.Export(t.Context(), binding.Source, pending.acceptedAt, pending.acceptedAt)
	if err != nil || !reflect.DeepEqual(preserved, exported.Receipts) {
		t.Fatalf("release export did not preserve standby evidence: %+v, %v", exported.Receipts, err)
	}
	t.Log("archive witness: missing body and missing confirmation both fail closed, replay succeeds after catch-up")
}

func pauseArchiveWitness(t *testing.T, observerDB *sql.DB) {
	t.Helper()
	pitrExec(t, observerDB, "SELECT pg_wal_replay_pause()")
	pitrWait(t, "archive witness to pause WAL replay", func(ctx context.Context) (bool, error) {
		var paused bool
		err := observerDB.QueryRowContext(ctx, "SELECT pg_get_wal_replay_pause_state()='paused'").Scan(&paused)
		return paused, err
	})
}

func setArchiveSyncNames(t *testing.T, db *sql.DB, names string) {
	t.Helper()
	pitrExec(t, db, "ALTER SYSTEM SET synchronous_standby_names TO "+pitrSetting(names))
	pitrExec(t, db, "SELECT pg_reload_conf()")
	pitrWait(t, "archive primary to load synchronous standby configuration", func(ctx context.Context) (bool, error) {
		var applied string
		err := db.QueryRowContext(ctx, "SHOW synchronous_standby_names").Scan(&applied)
		return applied == names, err
	})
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
