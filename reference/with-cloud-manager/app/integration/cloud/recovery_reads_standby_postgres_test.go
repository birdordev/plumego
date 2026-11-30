package cloudtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/services/events"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/pgstandby"
)

func TestAcceptanceRecoveryReadsRejectLaggingStandby(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_FAILOVER") != "1" {
		t.Skip("set CLOUD_MANAGER_TEST_FAILOVER=1 to run the PostgreSQL promotion drill")
	}
	ctx := t.Context()
	primary, standby, _ := newPITRClusters(t)
	source := primary.start(t)
	cloud := seedPITRPower(t, source)
	sourceAPI := pitrAPI(t, source)
	const sink = "fixture-audit"
	profile := filepath.Join(t.TempDir(), "events.json")
	config, err := json.Marshal([]delivery.Config{{ID: sink, Tenant: "tenant", Project: "project",
		Endpoint: "https://receiver.invalid/events", Secret: strings.Repeat("x", 32)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, config, 0600); err != nil {
		t.Fatal(err)
	}
	if err := events.RunEventCommand(ctx, source, []string{"event-register", sink}, profile, nil, io.Discard); err != nil {
		t.Fatal(err)
	}

	store := operations.NewStore(source)
	fence, err := store.FreezeRecoveryDispatch(ctx, "fixture/recovery/freeze")
	if err != nil || fence.CutoffAt == nil {
		t.Fatalf("freeze recovery dispatch: %+v, %v", fence, err)
	}
	proof := operations.RecoveryProof{Version: 1, Generation: fence.Generation, FreezeEvidence: fence.FreezeEvidence,
		Evidence: "fixture/recovery/thaw", CutoffAt: *fence.CutoffAt, CoverageFrom: fence.CutoffAt.Add(-time.Hour),
		ExpectedOperations: []operations.RecoveryAdmission{}}
	runRecovery := signedRecoveryReadCommand(t, proof)
	requireRecoveryReadResult(t, func(out *bytes.Buffer) error { return runRecovery(source, out, "preview") }, nil, `"ready_to_thaw":true`)

	replica := startCloudFailoverReplica(t, primary, standby, "recovery_reads")
	pauseArchiveWitness(t, replica)
	requireRecoveryReadResult(t, func(out *bytes.Buffer) error {
		return runRecovery(source, out, "thaw", "1", proof.FreezeEvidence, proof.Evidence)
	}, nil, `"frozen":false`)

	accepted := submitPITRPower(t, sourceAPI, cloud, "start", "post-standby-receipt")
	var terminalAt time.Time
	if err := source.QueryRowContext(ctx, `WITH settled AS (
		UPDATE cmp_instance_operations SET status='succeeded' WHERE operation_id=$1 RETURNING operation_id
	) INSERT INTO cmp_instance_operation_events(operation_id,status,recorded_at)
	SELECT operation_id,'succeeded',clock_timestamp() FROM settled RETURNING recorded_at`, accepted.ID).Scan(&terminalAt); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(delivery.ReceiptManifest{Sink: sink, Tenant: "tenant", Project: "project",
		Coverage: &delivery.ReceiptCoverage{From: terminalAt, Until: terminalAt.Add(time.Microsecond)}, Receipts: []delivery.TerminalReceipt{}})
	if err != nil {
		t.Fatal(err)
	}
	reconcile := func(db *sql.DB, out *bytes.Buffer) error {
		return events.RunEventCommand(ctx, db, []string{"event-reconcile", sink}, profile, bytes.NewReader(manifest), out)
	}
	requireRecoveryReadResult(t, func(out *bytes.Buffer) error { return reconcile(source, out) },
		events.ErrEventReconciliationIncomplete, `"receiver_missing":1`)

	for _, command := range []string{"status", "preview", "event-reconcile"} {
		t.Run(command, func(t *testing.T) {
			requireRecoveryReadResult(t, func(out *bytes.Buffer) error {
				if command == "event-reconcile" {
					return reconcile(replica, out)
				}
				return runRecovery(replica, out, command)
			}, pgstandby.ErrPrimaryRequired, "")
		})
	}

	pitrExec(t, replica, "SELECT pg_wal_replay_resume()")
	pitrWait(t, "terminal event replay", func(ctx context.Context) (bool, error) {
		var found bool
		err := replica.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM cmp_instance_operation_events
			WHERE operation_id=$1 AND status='succeeded')`, accepted.ID).Scan(&found)
		return found, err
	})
	pitrCommand(t, "pg_ctl", "-D", primary.data, "-m", "fast", "-w", "stop")
	assertCloudPrimaryStopped(t, primary)
	pitrCommand(t, "pg_ctl", "-D", standby.data, "-w", "-t", "20", "promote")
	requireRecoveryReadResult(t, func(out *bytes.Buffer) error { return runRecovery(replica, out, "status") }, nil, `"frozen":false`)
	requireRecoveryReadResult(t, func(out *bytes.Buffer) error { return reconcile(replica, out) },
		events.ErrEventReconciliationIncomplete, `"receiver_missing":1`)
}

func signedRecoveryReadCommand(t *testing.T, proof operations.RecoveryProof) func(*sql.DB, io.Writer, ...string) error {
	t.Helper()
	key, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	keyFile, signature := filepath.Join(root, "reviewer.pub"), filepath.Join(root, "proof.sig")
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(key)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(signature, ed25519.Sign(private, raw), 0600); err != nil {
		t.Fatal(err)
	}
	return func(db *sql.DB, out io.Writer, args ...string) error {
		if args[0] != "status" {
			args = append(args, "--signature", signature)
		}
		return commands.RunOperationRecovery(t.Context(), operations.NewStore(db), args, keyFile, bytes.NewReader(raw), out)
	}
}

func requireRecoveryReadResult(t *testing.T, run func(*bytes.Buffer) error, wantErr error, wantOutput string) {
	t.Helper()
	var out bytes.Buffer
	if err := run(&out); !errors.Is(err, wantErr) ||
		(wantOutput == "" && out.Len() != 0) || (wantOutput != "" && !strings.Contains(out.String(), wantOutput)) {
		t.Fatalf("recovery read output %q, err = %v; want output %q, err = %v", &out, err, wantOutput, wantErr)
	}
}
