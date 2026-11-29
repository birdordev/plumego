//go:build linux || darwin

package kvmtest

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
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

func verifyLiveMigrationMeasurementArchive(t *testing.T, api http.Handler, receipt kvm.LiveMigration) {
	t.Helper()
	build := strings.Repeat("d", 40)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, build)
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	hash := func(data []byte) string {
		digest := sha256.Sum256(data)
		return hex.EncodeToString(digest[:])
	}
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	encode := func(value any) []byte {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	archive := func(name string, data []byte) map[string]string {
		t.Helper()
		write(name, data)
		return map[string]string{"path": name, "sha256": hash(data)}
	}
	sentinel := []byte("guest integrity fixture for a recorded migration")
	limit := receipt.CompletedAt.Sub(*receipt.DispatchedAt).Milliseconds() + 1
	if limit < 1 {
		t.Fatalf("invalid control-plane timing: %+v", receipt)
	}
	policy := encode(map[string]any{
		"version": 1, "tenant": "lab", "project": "compute", "site": "site-a", "vm_id": receipt.VM, "migration_id": receipt.ID,
		"source_host": receipt.Source, "source_uuid": fixtureKVMUUID, "target_host": receipt.Target, "target_uuid": fixtureMigrationUUID,
		"api_base": server.URL, "api_revision": build, "reviewer_public_key": hex.EncodeToString(public),
		"from": receipt.RequestedAt.Add(-time.Second), "until": time.Now().UTC(), "integrity_sha256": hash(sentinel),
		"max_sample_gap_ms": limit, "max_success_gap_ms": limit,
	})
	trace := encode(map[string]any{
		"version": 1, "vm_id": receipt.VM, "migration_id": receipt.ID,
		"samples": []map[string]any{{"at": receipt.DispatchedAt, "ok": true}, {"at": receipt.CompletedAt, "ok": true}},
	})
	payload := encode(map[string]any{
		"version": 1, "policy_sha256": hash(policy), "migration_revision": receipt.Revision,
		"trace": archive("trace.json", trace), "integrity_before": archive("before.dat", sentinel), "integrity_after": archive("after.dat", sentinel),
		"integrity_before_at": receipt.DispatchedAt, "integrity_after_at": receipt.CompletedAt, "rollback": archive("rollback.log", []byte("fixture rollback log")),
	})
	args := []string{"verify-live-migration", "lab", "compute", "--policy", write("policy.json", policy),
		"--signature", write("evidence.sig", ed25519.Sign(private, payload)), "--artifacts", dir}
	var output bytes.Buffer
	verify := func(token string) error {
		return commands.RunOperationsClient(t.Context(), args, server.URL, token, bytes.NewReader(payload), &output, server.Client().Transport)
	}
	if err := verify(fixtureKVMOperator); err != nil {
		t.Fatal(err)
	}
	var report struct {
		TargetUUID string            `json:"target_uuid"`
		Receipt    kvm.LiveMigration `json:"receipt"`
		Evidence   string            `json:"evidence_sha256"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Receipt.ID != receipt.ID || report.Receipt.VerifiedSourceUUID != fixtureKVMUUID ||
		report.TargetUUID != fixtureMigrationUUID || report.Evidence != hash(payload) {
		t.Fatalf("wrong live migration verification report: %+v", report)
	}
	output.Reset()
	if err := verify(fixtureKVMGuest); err == nil || !strings.Contains(err.Error(), "HTTP 403") || output.Len() != 0 {
		t.Fatalf("unexpected cross-tenant verification result: %v", err)
	}
}
