package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceOperationRecoveryFence(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	target := priorityRolloutTargets()[0]
	fixture := target.fixture()
	seedPowerDrillData(t, db, fixture, target.parked)
	api := pitrAPI(t, db)
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	command := func(args ...string) operations.RecoveryFence {
		t.Helper()
		if !cloudmanager.ValidCommand(append([]string{"operation-recovery"}, args...)) {
			t.Fatalf("startup rejected operation-recovery %q", args)
		}
		var output bytes.Buffer
		if err := commands.RunOperationRecovery(ctx, store, args, "", nil, &output); err != nil {
			t.Fatal(err)
		}
		var state operations.RecoveryFence
		if err := json.Unmarshal(output.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	if got := command("status"); got.Frozen || got.Generation != 0 || got.CutoffAt != nil {
		t.Fatalf("unexpected initial recovery fence: %+v", got)
	}
	pitrExec(t, db, `WITH s AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'volume',1,now()) RETURNING scope_id
	) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
	SELECT scope_id,disk,'fixture-volume','available',1 FROM s CROSS JOIN unnest(ARRAY[$3,$4]::text[]) AS disk`,
		fixture.provider, fixture.region, fixture.volumeID(), "disk-other")
	oldInput := operations.Input{Account: fixture.provider, Region: fixture.region, AssetID: fixture.instance,
		Action: "attach-volume", VolumeID: fixture.volumeID(), VolumeRevision: 1}
	submitOld := func() operations.Operation {
		t.Helper()
		op, err := store.Submit(ctx, pitrServiceToken, scope, "restored-queued", 1, oldInput)
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	old := submitOld()
	pitrExec(t, db, `UPDATE cmp_operation_tasks SET status='leased',lease_owner='pre-restore-worker',
		lease_until=clock_timestamp()+interval '1 minute',attempts=1 WHERE id=$1`, old.ID)
	previousSnapshot, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = previousSnapshot.Rollback() }()
	var snapshotFrozen bool
	if err := previousSnapshot.QueryRowContext(ctx, `SELECT frozen FROM cmp_operation_recovery_fence WHERE singleton`).Scan(&snapshotFrozen); err != nil || snapshotFrozen {
		t.Fatalf("could not establish pre-freeze worker snapshot: %t, %v", snapshotFrozen, err)
	}
	const freezeRef, thawRef = "drill/recovery-01/freeze", "drill/recovery-01/readback"
	frozen := command("freeze", freezeRef)
	if !frozen.Frozen || frozen.Generation != 1 || frozen.CutoffAt == nil || frozen.Undispatched != 1 || frozen.PendingReadback != 0 {
		t.Fatalf("restored queue was not held: %+v", frozen)
	}
	if retry := command("freeze", freezeRef); !retry.Frozen || retry.Generation != frozen.Generation || !retry.CutoffAt.Equal(*frozen.CutoffAt) {
		t.Fatalf("retried freeze changed its boundary: %+v", retry)
	}
	assertTransitionBlocked := func(id, status, reason string) {
		t.Helper()
		updated, err := db.ExecContext(ctx, `UPDATE cmp_instance_operations SET status=$2,outcome_reason=$3 WHERE operation_id=$1`, id, status, reason)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := updated.RowsAffected(); err != nil || n != 0 {
			t.Fatalf("recovery allowed transition to %s: %d rows, error %v", status, n, err)
		}
	}
	assertTransitionBlocked(old.ID, "applying", "dispatch_recorded")
	_, err = previousSnapshot.ExecContext(ctx, `UPDATE cmp_instance_operations SET status='applying' WHERE operation_id=$1`, old.ID)
	var staleSnapshot *pgconn.PgError
	if !errors.As(err, &staleSnapshot) || staleSnapshot.Code != "40001" {
		t.Fatalf("pre-freeze transaction snapshot survived the database fence: %v", err)
	}
	if err := previousSnapshot.Rollback(); err != nil {
		t.Fatal(err)
	}
	proof := operations.RecoveryProof{Version: 1, Generation: frozen.Generation, FreezeEvidence: freezeRef, Evidence: thawRef,
		CutoffAt: *frozen.CutoffAt, CoverageFrom: old.CreatedAt.Add(-time.Minute),
		ExpectedOperations: []operations.RecoveryAdmission{proofAdmission(old, "failed")}}
	placeholder := sha256.Sum256([]byte("store-only-verifier-regression"))
	for _, attempt := range []struct {
		generation int64
		freezeRef  string
		want       error
	}{
		{1, freezeRef, operations.ErrRecoveryUnresolved},
		{2, freezeRef, operations.ErrConflict},
		{1, "other-restore-boundary", operations.ErrConflict},
	} {
		candidate := proof
		candidate.Generation, candidate.FreezeEvidence = attempt.generation, attempt.freezeRef
		if _, err := store.ThawRecoveryDispatch(ctx, candidate, placeholder); !errors.Is(err, attempt.want) {
			t.Fatalf("unexpected thaw response: %v, want %v", err, attempt.want)
		}
	}
	if canceled, err := store.CancelBeforeDispatch(ctx, pitrServiceToken, scope, old.ID); err != nil || canceled.Status != "failed" {
		t.Fatalf("could not dispose of the quarantined operation: %+v, %v", canceled, err)
	}
	if replay := submitOld(); replay.ID != old.ID || replay.Status != "failed" {
		t.Fatalf("the original idempotency key recreated a canceled task: %+v", replay)
	}
	newOperation := submitPITRPower(t, api, fixture, "start", "new-after-restore")
	if !newOperation.CreatedAt.After(*frozen.CutoffAt) {
		t.Fatal("new admission did not follow the recovery cutoff")
	}
	assertTransitionBlocked(newOperation.ID, "applying", "dispatch_recorded")
	var excluded bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM cmp_operation_cooldown_blocked_claims WHERE task_id=$1)`, newOperation.ID).Scan(&excluded); err != nil || !excluded {
		t.Fatalf("new task was eligible before thaw: %t, %v", excluded, err)
	}
	_, legacyErr := db.ExecContext(ctx, `WITH changed AS (
		UPDATE cmp_operation_recovery_fence SET frozen=false WHERE singleton RETURNING generation
	) INSERT INTO cmp_operation_recovery_fence_events(generation,action,evidence_ref)
	SELECT generation,'thaw','fixture/old-cli' FROM changed`)
	var legacyConstraint *pgconn.PgError
	if !errors.As(legacyErr, &legacyConstraint) || legacyConstraint.Code != "23514" || !command("status").Frozen {
		t.Fatalf("legacy thaw could bypass the signed proof and reopen dispatch: %v", legacyErr)
	}
	key, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	keyFile, signatureFile := filepath.Join(dir, "reviewer.pub"), filepath.Join(dir, "proof.sig")
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(key)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runSigned := func(candidate operations.RecoveryProof, tamper bool, args ...string) ([]byte, error) {
		t.Helper()
		raw, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(signatureFile, ed25519.Sign(private, raw), 0600); err != nil {
			t.Fatal(err)
		}
		if tamper {
			raw = append(raw, '\n')
		}
		args = append(args, "--signature", signatureFile)
		if !cloudmanager.ValidCommand(append([]string{"operation-recovery"}, args...)) {
			t.Fatalf("startup declined signed recovery command %q", args)
		}
		var output bytes.Buffer
		err = commands.RunOperationRecovery(ctx, store, args, keyFile, bytes.NewReader(raw), &output)
		return output.Bytes(), err
	}
	runThaw := func(candidate operations.RecoveryProof, tamper bool) (operations.RecoveryFence, error) {
		t.Helper()
		output, err := runSigned(candidate, tamper, "thaw", "1", freezeRef, thawRef)
		var state operations.RecoveryFence
		if err == nil {
			if err := json.Unmarshal(output, &state); err != nil {
				t.Fatal(err)
			}
		}
		return state, err
	}
	runPreview := func(candidate operations.RecoveryProof, options ...string) operations.RecoveryPreview {
		t.Helper()
		output, err := runSigned(candidate, false, append([]string{"preview"}, options...)...)
		if err != nil {
			t.Fatal(err)
		}
		var report operations.RecoveryPreview
		if err := json.Unmarshal(output, &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	missing := proof
	missing.ExpectedOperations = append(missing.ExpectedOperations, proofAdmission(old, "failed"))
	missing.ExpectedOperations[1].ID = "independently-accepted-but-missing"
	wrongScope := proof
	wrongItem := proof.ExpectedOperations[0]
	wrongItem.Project = "other-project"
	wrongScope.ExpectedOperations = []operations.RecoveryAdmission{wrongItem}
	wrongReceipt := proof
	receipt := "different-provider-request"
	wrongItem = proof.ExpectedOperations[0]
	wrongItem.ProviderRequestID = &receipt
	wrongReceipt.ExpectedOperations = []operations.RecoveryAdmission{wrongItem}
	wrongCutoff := proof
	wrongCutoff.CutoffAt = proof.CutoffAt.Add(time.Microsecond)
	uncovered := proof
	uncovered.ExpectedOperations = []operations.RecoveryAdmission{}
	uncoveredEarlier := uncovered
	uncoveredEarlier.CoverageFrom = old.CreatedAt.Add(time.Microsecond)
	mixed := missing
	mixed.ExpectedOperations = append([]operations.RecoveryAdmission(nil), missing.ExpectedOperations...)
	mixed.ExpectedOperations[0].Status = "succeeded"
	first := runPreview(mixed, "--limit", "1")
	if first.ReadyToThaw || first.CheckedAt.IsZero() || first.Counts["terminal_mismatch"] != 1 || first.Counts["missing"] != 1 ||
		len(first.Findings) != 1 || first.NextAfter != old.ID || first.Findings[0].ID != old.ID || first.Findings[0].RestoredStatus != "failed" {
		t.Fatalf("recovery preview did not give complete counts and first page: %+v", first)
	}
	second := runPreview(mixed, "--limit", "1", "--after", first.NextAfter)
	if second.ReadyToThaw || second.NextAfter != "" || second.ProofSHA256 != first.ProofSHA256 || len(second.Findings) != 1 ||
		second.Findings[0].State != "missing" || second.Findings[0].RestoredStatus != "" {
		t.Fatalf("wrong recovery preview second page: %+v", second)
	}
	if report := runPreview(wrongScope); len(report.Findings) != 1 || report.Findings[0].State != "admission_mismatch" ||
		report.Findings[0].RestoredStatus != "" || report.Findings[0].ReceiptRecorded {
		t.Fatalf("mismatched scope disclosed restored details: %+v", report)
	}
	if report := runPreview(wrongReceipt); len(report.Findings) != 1 || report.Findings[0].State != "receipt_mismatch" {
		t.Fatalf("receipt mismatch not classified: %+v", report)
	}
	if report := runPreview(uncoveredEarlier); len(report.Findings) != 1 || report.Findings[0].State != "uncovered" {
		t.Fatalf("operation touched during recovery could be omitted: %+v", report)
	}
	if ready := runPreview(proof); !ready.ReadyToThaw || !ready.Fence.Frozen || ready.Counts["matched"] != 1 || len(ready.Findings) != 0 {
		t.Fatalf("complete proof changed freeze or was not ready: %+v", ready)
	}
	var terminalEventID int64
	var terminalAt time.Time
	if err := db.QueryRowContext(ctx, `SELECT event_id,recorded_at FROM cmp_instance_operation_events
		WHERE operation_id=$1 AND status='failed' ORDER BY event_id DESC LIMIT 1`, old.ID).Scan(&terminalEventID, &terminalAt); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, status string
		at           time.Time
	}{
		{"history lacks a terminal event", "queued", terminalAt},
		{"history has another outcome", "succeeded", terminalAt},
		{"terminal event predates admission", "failed", old.CreatedAt.Add(-time.Microsecond)},
		{"terminal event is in the future", "failed", frozen.CutoffAt.Add(time.Hour)},
	} {
		pitrExec(t, db, `UPDATE cmp_instance_operation_events SET status=$2,recorded_at=$3 WHERE event_id=$1`, terminalEventID, tc.status, tc.at)
		preview := runPreview(proof)
		if preview.ReadyToThaw || !preview.Fence.Frozen || preview.Counts["terminal_event_mismatch"] != 1 ||
			len(preview.Findings) != 1 || preview.Findings[0].ID != old.ID || preview.Findings[0].State != "terminal_event_mismatch" {
			t.Fatalf("%s: preview accepted inconsistent terminal evidence: %+v", tc.name, preview)
		}
		if _, err := runThaw(proof, false); !errors.Is(err, operations.ErrRecoveryAdmissionMismatch) || !command("status").Frozen {
			t.Fatalf("%s: thaw accepted inconsistent terminal evidence: %v", tc.name, err)
		}
	}
	pitrExec(t, db, `UPDATE cmp_instance_operation_events SET status='failed',recorded_at=$2 WHERE event_id=$1`, terminalEventID, terminalAt)
	pitrExec(t, db, `INSERT INTO cmp_instance_operation_events (operation_id,status) VALUES ($1,'queued')`, old.ID)
	if report := runPreview(proof); report.ReadyToThaw || report.Counts["terminal_event_mismatch"] != 1 {
		t.Fatalf("an earlier terminal event masked a newer inconsistent event: %+v", report)
	}
	if _, err := runThaw(proof, false); !errors.Is(err, operations.ErrRecoveryAdmissionMismatch) || !command("status").Frozen {
		t.Fatalf("a newer inconsistent event did not block thaw: %v", err)
	}
	pitrExec(t, db, `DELETE FROM cmp_instance_operation_events WHERE operation_id=$1 AND event_id>$2`, old.ID, terminalEventID)
	if _, err := runSigned(proof, true, "preview"); err == nil {
		t.Fatal("preview accepted a tampered signature input")
	}
	for _, test := range []struct {
		proof operations.RecoveryProof
		want  error
	}{
		{missing, operations.ErrRecoveryAdmissionMissing},
		{wrongScope, operations.ErrRecoveryAdmissionMismatch},
		{wrongReceipt, operations.ErrRecoveryAdmissionMismatch},
		{uncovered, operations.ErrRecoveryAdmissionUncovered},
		{uncoveredEarlier, operations.ErrRecoveryAdmissionUncovered},
	} {
		if _, err := runThaw(test.proof, false); !errors.Is(err, test.want) || !command("status").Frozen {
			t.Fatalf("failed proof changed recovery state: %v, want %v", err, test.want)
		}
	}
	if _, err := runThaw(wrongCutoff, false); err == nil || !strings.Contains(err.Error(), "conflicts") || !command("status").Frozen {
		t.Fatalf("proof for a different restore boundary opened dispatch: %v", err)
	}
	if _, err := runThaw(proof, true); err == nil || !strings.Contains(err.Error(), "proof or signature") || !command("status").Frozen {
		t.Fatalf("tampered signed bytes opened recovery: %v", err)
	}
	proof.Version = operations.RecoveryProofResourceKindVersion
	if output, err := runSigned(proof, false, "preview"); err == nil || len(output) != 0 {
		t.Fatalf("typed proof accepted a missing resource kind: %v", err)
	}
	proof.ExpectedOperations[0].ResourceKind = "volume"
	if report := runPreview(proof); report.ReadyToThaw || report.Counts["admission_mismatch"] != 1 ||
		len(report.Findings) != 1 || report.Findings[0].RestoredStatus != "" {
		t.Fatalf("incorrect resource kind was not treated as a scope mismatch: %+v", report)
	}
	if _, err := runThaw(proof, false); !errors.Is(err, operations.ErrRecoveryAdmissionMismatch) || !command("status").Frozen {
		t.Fatalf("incorrect resource kind did not block thaw: %v", err)
	}
	proof.ExpectedOperations[0].ResourceKind = string(old.ResourceKind)
	if report := runPreview(proof); !report.ReadyToThaw || report.Counts["matched"] != 1 {
		t.Fatalf("correct resource kind did not match: %+v", report)
	}
	proof.Version, proof.RequireArchiveResourceBinding = operations.RecoveryProofVersion, true
	if output, err := runSigned(proof, false, "preview"); err == nil || len(output) != 0 {
		t.Fatalf("strict proof accepted an admission without archived targets: %v", err)
	}
	proof.ExpectedOperations[0].AssetID, proof.ExpectedOperations[0].VolumeID = &oldInput.AssetID, &oldInput.VolumeID
	pitrExec(t, db, `UPDATE cmp_instance_operations SET volume_id='disk-other' WHERE operation_id=$1`, old.ID)
	if report := runPreview(proof); report.ReadyToThaw || report.Counts["admission_mismatch"] != 1 ||
		len(report.Findings) != 1 || report.Findings[0].RestoredStatus != "" {
		t.Fatalf("the restored volume substitution did not invalidate the preview: %+v", report)
	}
	if _, err := runThaw(proof, false); !errors.Is(err, operations.ErrRecoveryAdmissionMismatch) || !command("status").Frozen {
		t.Fatalf("restored volume substitution opened dispatch: %v", err)
	}
	pitrExec(t, db, `UPDATE cmp_instance_operations SET volume_id=$2 WHERE operation_id=$1`, old.ID, oldInput.VolumeID)
	wrongAsset := "unrelated-instance"
	proof.ExpectedOperations[0].AssetID = &wrongAsset
	if _, err := runThaw(proof, false); !errors.Is(err, operations.ErrRecoveryAdmissionMismatch) || !command("status").Frozen {
		t.Fatalf("instance substitution opened dispatch: %v", err)
	}
	proof.ExpectedOperations[0].AssetID = &oldInput.AssetID
	opened, err := runThaw(proof, false)
	rawProof, marshalErr := json.Marshal(proof)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	approvedDigest := sha256.Sum256(rawProof)
	if err != nil || opened.Frozen || opened.Generation != 1 || opened.ThawEvidence != thawRef || opened.Undispatched != 0 ||
		opened.PendingReadback != 0 || opened.ThawProofSHA256 != hex.EncodeToString(approvedDigest[:]) ||
		opened.VerifiedOperations == nil || *opened.VerifiedOperations != 1 {
		t.Fatalf("unexpected thaw state: %+v, error %v", opened, err)
	}
	if retry, err := runThaw(proof, false); err != nil || retry.Frozen || retry.Generation != opened.Generation {
		t.Fatalf("duplicate thaw changed its result: %+v", retry)
	}
	if _, err := runThaw(uncovered, false); err == nil {
		t.Fatal("different signed bytes replayed an already completed thaw")
	}
	assertTransitionBlocked(old.ID, "applying", "dispatch_recorded")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	worker := startPITRWorker(t, db, pitrWorkerProfile(t, fixture), "dispatch", cloudFixtureTransport{endpoint, server.Client().Transport})
	waitPITRDone(t, db, newOperation.ID)
	worker()
	assertPITREvidence(t, db, newOperation.ID, "succeeded", "done", false)
	if fixture.writes.Load() != 1 {
		t.Fatalf("thaw sent %d provider mutations, want one new operation", fixture.writes.Load())
	}
	var auditCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_operation_recovery_fence_events
		WHERE generation=1 AND database_user=session_user AND evidence_ref IN ($1,$2)`, freezeRef, thawRef).Scan(&auditCount); err != nil || auditCount != 2 {
		t.Fatalf("recovery audit count=%d, error %v", auditCount, err)
	}
	future := submitPITRPower(t, api, fixture, "stop", "existing-admission-ahead-of-clock")
	pitrExec(t, db, `UPDATE cmp_instance_operations SET status='awaiting_approval',created_at=clock_timestamp()+interval '1 hour'
		WHERE operation_id=$1`, future.ID)
	pitrExec(t, db, `INSERT INTO cmp_operation_approval_deadlines (operation_id,tenant_id,project_id,expires_at)
		VALUES ($1,'tenant','project',clock_timestamp()-interval '1 second')`, future.ID)
	next := command("freeze", "drill/recovery-02/freeze")
	if !next.Frozen || next.Generation != 2 || next.Undispatched != 1 || next.CutoffAt == nil || !next.CutoffAt.After(*opened.CutoffAt) {
		t.Fatalf("later pre-existing admission escaped the recovery cutoff: %+v", next)
	}
	if _, err := store.ThawRecoveryDispatch(ctx, proof, placeholder); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("old retry could open a different recovery: %v", err)
	}
	assertTransitionBlocked(future.ID, "failed", "approval_expired")
	expiry, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = expiry.Rollback() }()
	if err := operations.ExpireProjectApprovals(ctx, expiry, "tenant", "project"); err != nil {
		t.Fatal(err)
	}
	if err := expiry.Commit(); err != nil {
		t.Fatal(err)
	}
	if state := command("status"); state.Undispatched != 1 {
		t.Fatalf("automated expiry removed an operation awaiting recovery review: %+v", state)
	}
}

func proofAdmission(op operations.Operation, status string) operations.RecoveryAdmission {
	return operations.RecoveryAdmission{ID: op.ID, Tenant: "tenant", Project: "project", Account: op.Account, Region: op.Region,
		Action: op.Action, AcceptedAt: op.CreatedAt, Status: status}
}
