package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/handlers/admissionarchive"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceReconciledAdmissionRecoveryProof(t *testing.T) {
	ctx, db, archiveDB := t.Context(), dbtest.Open(t), dbtest.Open(t)
	fixture := seedPITRPower(t, db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	archive := delivery.NewAdmissionArchive(archiveDB)
	if err := archive.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	binding := delivery.ArchiveBinding{Source: "recovery-primary", Sink: "pitr-fixture", Tenant: scope.Tenant, Project: scope.Project,
		Secret: "fixture-archived-reconciliation-key-over-32-bytes"}
	archiveHandler, err := admissionarchive.New(archive, []delivery.ArchiveBinding{binding})
	if err != nil {
		t.Fatal(err)
	}
	archiveServer := httptest.NewTLSServer(archiveHandler)
	t.Cleanup(archiveServer.Close)
	destination, err := delivery.NewDestination(delivery.Config{ID: binding.Sink, Tenant: scope.Tenant, Project: scope.Project,
		Endpoint: archiveServer.URL + "/events", Secret: binding.Secret, IncludeAdmissions: true, AdmissionSchemaVersion: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := delivery.NewStore(db).Register(ctx, destination); err != nil {
		t.Fatal(err)
	}
	app := pitrAPI(t, db)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			app.ServeHTTP(w, r)
			return
		}
		res := httptest.NewRecorder()
		app.ServeHTTP(res, r)
		if res.Code != http.StatusAccepted {
			t.Errorf("admission did not commit before disconnect: %d", res.Code)
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(api.Close)
	const operationKey = "archived-lost-admission"
	start := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	input := operations.Input{Account: fixture.provider, Region: fixture.region, AssetID: fixture.instance, Action: "start"}
	manifest := map[string]any{"api_base": api.URL, "tenant": scope.Tenant, "project": scope.Project, "start_at": start,
		"duration_seconds": 1, "requests_per_second": 1, "workers": 1,
		"cases": []any{map[string]any{"name": "lost", "maximum_p95_ms": 5000}},
		"requests": []any{map[string]any{"case": "lost", "command": "submit", "idempotency_key": operationKey, "if_match": 1,
			"body": input, "expected_operations": []operations.Input{input}}}}
	workload, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	workloadFile := filepath.Join(dir, "workload.json")
	if err := os.WriteFile(workloadFile, workload, 0600); err != nil {
		t.Fatal(err)
	}
	var client, readback bytes.Buffer
	if err := commands.RunOperationsClient(ctx, []string{"measure-admission", scope.Tenant, scope.Project}, api.URL, pitrServiceToken,
		bytes.NewReader(workload), &client, nil); err == nil || !bytes.Contains(client.Bytes(), []byte(`"state":"unknown"`)) {
		t.Fatalf("could not establish lost admission: %s %v", &client, err)
	}
	store := operations.NewStore(db)
	const freezeRef, thawRef = "drill/reconciled/freeze", "drill/reconciled/readback"
	fence, err := store.FreezeRecoveryDispatch(ctx, freezeRef)
	if err != nil || fence.CutoffAt == nil || fence.Undispatched != 1 {
		t.Fatalf("freeze failed: %+v %v", fence, err)
	}
	if err := commands.RunOperationsClient(ctx, []string{"reconcile-admission", scope.Tenant, scope.Project, "--workload", workloadFile}, api.URL,
		pitrServiceToken, bytes.NewReader(client.Bytes()), &readback, nil); err != nil {
		t.Fatalf("readback failed: %s %v", &readback, err)
	}
	op, err := store.AdmissionReceipt(ctx, pitrServiceToken, scope, operationKey)
	if err != nil || op.ID == "" {
		t.Fatalf("fixture operation missing: %+v %v", op, err)
	}
	review, err := json.Marshal(map[string]any{"version": 1, "generation": fence.Generation, "freeze_evidence_ref": freezeRef,
		"evidence_ref": thawRef, "coverage_from": start, "cutoff_at": fence.CutoffAt, "require_archive_resource_binding": true,
		"outcomes":        []any{map[string]any{"operation_id": op.ID, "tenant": scope.Tenant, "project": scope.Project, "status": "failed"}},
		"reconciliations": []any{map[string]string{"workload": string(workload), "client_report": client.String(), "reconciliation": readback.String()}}})
	if err != nil {
		t.Fatal(err)
	}
	var draft bytes.Buffer
	if err := commands.RunAdmissionArchiveProof(ctx, archive, binding.Source, bytes.NewReader(review), &draft); err == nil || draft.Len() != 0 {
		t.Fatal("proof was emitted without an independent durable archive")
	}
	receiver := pitrEventReceiver{db: archiveDB, server: archiveServer, destination: destination}
	receiver.publish(t, db)
	entries, err := archive.Lookup(ctx, binding.Source, []string{op.ID})
	if err != nil || len(entries) != 1 || entries[0].ConfirmedAt == nil || !entries[0].ConfirmedAt.After(*fence.CutoffAt) {
		t.Fatalf("independent confirmation was not after the cutoff: %+v %v", entries, err)
	}
	if err := commands.RunAdmissionArchiveProof(ctx, archive, binding.Source, bytes.NewReader(review), &draft); err != nil {
		t.Fatalf("independent archive did not complete the draft: %v", err)
	}
	var proof operations.RecoveryProof
	reconciliationDigest := sha256.Sum256(readback.Bytes())
	if err := json.Unmarshal(draft.Bytes(), &proof); err != nil || proof.Validate() != nil || proof.Version != operations.RecoveryProofReconciliationVersion ||
		len(proof.ClientReportSHA256) != 0 || len(proof.AdmissionReconciliationSHA256) != 1 ||
		proof.AdmissionReconciliationSHA256[0] != hex.EncodeToString(reconciliationDigest[:]) || len(proof.ExpectedOperations) != 1 ||
		proof.ExpectedOperations[0].AssetID == nil || *proof.ExpectedOperations[0].AssetID != input.AssetID {
		t.Fatalf("unexpected reconciled draft: %s %v", &draft, err)
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	publicFile, signature := filepath.Join(dir, "reviewer.pub"), filepath.Join(dir, "proof.sig")
	if err := os.WriteFile(publicFile, []byte(hex.EncodeToString(public)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(signature, ed25519.Sign(private, draft.Bytes()), 0600); err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(draft.Bytes(), []byte(proof.AdmissionReconciliationSHA256[0]), bytes.Repeat([]byte{'0'}, 64), 1)
	var rejected bytes.Buffer
	if err := commands.RunOperationRecovery(ctx, store, []string{"preview", "--signature", signature}, publicFile,
		bytes.NewReader(changed), &rejected); err == nil || rejected.Len() != 0 {
		t.Fatal("signature accepted a substituted reconciliation digest")
	}
	preview := func(ready bool) {
		t.Helper()
		var output bytes.Buffer
		if err := commands.RunOperationRecovery(ctx, store, []string{"preview", "--signature", signature}, publicFile,
			bytes.NewReader(draft.Bytes()), &output); err != nil {
			t.Fatal(err)
		}
		var state operations.RecoveryPreview
		if err := json.Unmarshal(output.Bytes(), &state); err != nil || state.ReadyToThaw != ready {
			t.Fatalf("unexpected thaw readiness: %s %v", &output, err)
		}
	}
	preview(false)
	if _, err := store.CancelBeforeDispatch(ctx, pitrServiceToken, scope, op.ID); err != nil {
		t.Fatal(err)
	}
	preview(true)
	var output bytes.Buffer
	if err := commands.RunOperationRecovery(ctx, store, []string{"thaw", "1", freezeRef, thawRef, "--signature", signature}, publicFile,
		bytes.NewReader(draft.Bytes()), &output); err != nil {
		t.Fatal(err)
	}
	var thawed operations.RecoveryFence
	if err := json.Unmarshal(output.Bytes(), &thawed); err != nil || thawed.Frozen || thawed.VerifiedOperations == nil || *thawed.VerifiedOperations != 1 {
		t.Fatalf("verified recovery did not thaw: %s %v", &output, err)
	}
}
