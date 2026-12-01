package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
)

const pitrArchiveSource = "pitr-source"

func (r pitrEventReceiver) archiveProof(t *testing.T, from time.Time, fence operations.RecoveryFence, dispositions map[string]string) (operations.RecoveryProof, []byte) {
	t.Helper()
	outcomes := make([]map[string]string, 0, len(dispositions))
	for id, status := range dispositions {
		outcomes = append(outcomes, map[string]string{"operation_id": id, "tenant": "tenant", "project": "project", "status": status})
	}
	input, err := json.Marshal(map[string]any{
		"version": 1, "generation": fence.Generation, "freeze_evidence_ref": fence.FreezeEvidence,
		"evidence_ref": "fixture/pitr/reviewed-evidence", "cutoff_at": fence.CutoffAt, "coverage_from": from, "outcomes": outcomes,
	})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := commands.RunAdmissionArchiveProof(t.Context(), delivery.NewAdmissionArchive(r.db), pitrArchiveSource, bytes.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	var proof operations.RecoveryProof
	if err := json.Unmarshal(output.Bytes(), &proof); err != nil {
		t.Fatal(err)
	}
	if proof.Version != operations.RecoveryProofVersion || len(proof.ExpectedOperations) != len(dispositions) ||
		!proof.ExpectedOperations[0].AcceptedAt.Before(from) {
		t.Fatal("draft did not include the reviewed operation admitted before the coverage window")
	}
	for _, item := range proof.ExpectedOperations {
		if item.AssetID == nil || *item.AssetID == "" || item.VolumeID == nil || *item.VolumeID != "" {
			t.Fatal("signed archive proof lost the original target")
		}
	}
	return proof, output.Bytes()
}

func previewSignedArchiveProof(t *testing.T, store operations.Store, draft []byte) operations.RecoveryPreview {
	t.Helper()
	key, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	keyFile, sigFile := filepath.Join(root, "reviewer.pub"), filepath.Join(root, "proof.sig")
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(key)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigFile, ed25519.Sign(private, draft), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := commands.RunOperationRecovery(t.Context(), store, []string{"preview", "--signature", sigFile}, keyFile, bytes.NewReader(draft), &output); err != nil {
		t.Fatal(err)
	}
	var preview operations.RecoveryPreview
	if err := json.Unmarshal(output.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	return preview
}
