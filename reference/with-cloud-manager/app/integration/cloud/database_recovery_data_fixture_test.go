package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type databaseRecoveryReleaseFixture struct {
	Control  operations.DatabaseRecoveryEvidenceReport
	Raw      []byte
	Plan     models.DatabaseRecoveryDataPlan
	Witness  string
	Evidence []byte
	Signed   []byte
}

func captureDatabaseRecoveryFixtureData(t *testing.T, db *sql.DB, op operations.Operation, control operations.DatabaseRecoveryEvidenceReport) databaseRecoveryReleaseFixture {
	t.Helper()
	const runID = "117ea33f1e814112ab05b2bc422b52d1"
	const marker = "committed-after-recovery-point"
	query := func(source bool) []byte {
		t.Helper()
		var output string
		err := db.QueryRowContext(t.Context(), `SELECT string_agg($1||'|'||key||'|'||encode(sha256(convert_to(value,'UTF8')),'hex'),chr(10) ORDER BY key)
			FROM (VALUES ('sample-1','test-order-paid'),('sample-2','test-order-shipped'),('post-cut',$3::text)) AS rows(key,value)
			WHERE $2::bool OR key<>'post-cut'`, runID, source, marker).Scan(&output)
		if err != nil {
			t.Fatal(err)
		}
		return []byte(output)
	}
	target, source := query(false), query(true)
	cut := op.DatabaseRecoveryIntent.RestoreTime
	if cut.IsZero() {
		cut = control.Lifecycle.Dispatch.RecordedAt.Add(-time.Minute)
	}
	baseline, err := models.CaptureDatabaseRecoveryDataBaseline(bytes.NewReader(target), runID, cut.Add(-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(marker))
	plan := models.DatabaseRecoveryDataPlan{Baseline: baseline, RecoveryPoint: cut, PostCutSHA256: hex.EncodeToString(digest[:])}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	raw := marshalDatabaseRecoveryFixture(t, control)
	stamp := time.Now().UTC()
	request := map[string]any{
		"plan": plan, "control_plane": write("control-plane.json", raw), "post_cut_committed_at": cut.Add(time.Second),
		"source": map[string]any{"file": write("source.txt", source), "captured_at": stamp},
		"target": map[string]any{"file": write("target.txt", target), "captured_at": stamp},
	}
	var checked bytes.Buffer
	if err := commands.RunDatabaseRecoveryData([]string{"attest"}, bytes.NewReader(marshalDatabaseRecoveryFixture(t, request)), &checked); err != nil {
		t.Fatalf("数据库样本校验失败 %v", err)
	}
	if strings.Contains(checked.String(), marker) || strings.Contains(checked.String(), "test-order-paid") {
		t.Fatal("数据见证包含样本记录的原文")
	}
	witness, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return databaseRecoveryReleaseFixture{
		Control: control, Raw: raw, Plan: plan, Witness: hex.EncodeToString(witness),
		Evidence: checked.Bytes(), Signed: ed25519.Sign(key, checked.Bytes()),
	}
}

func marshalDatabaseRecoveryFixture(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
