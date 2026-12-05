package cloudtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	operationhttp "with-cloud-manager/app/handlers/operations"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
)

const mixedFailoverFreezeRef = "fixture/mixed-failover/freeze"
const mixedFailoverThawRef = "fixture/mixed-failover/reviewed"

func freezeMixedFailover(t *testing.T, binary, dsn string, source *sql.DB) (operations.RecoveryFence, time.Time) {
	t.Helper()
	data, err := runMixedRecovery(t.Context(), binary, dsn, "", nil, "freeze", mixedFailoverFreezeRef)
	var fence operations.RecoveryFence
	if decodeErr := json.Unmarshal(data, &fence); err != nil || decodeErr != nil || !fence.Frozen ||
		fence.Generation <= 0 || fence.FreezeEvidence != mixedFailoverFreezeRef || fence.CutoffAt == nil || fence.PendingReadback != 1 {
		t.Fatalf("源主库未冻结含在途操作的恢复代次: %v %v %s", err, decodeErr, data)
	}
	var frozenAt time.Time
	if err := source.QueryRowContext(t.Context(), `SELECT recorded_at FROM cmp_operation_recovery_fence_events
		WHERE generation=$1 AND action='freeze' AND evidence_ref=$2`, fence.Generation, fence.FreezeEvidence).Scan(&frozenAt); err != nil {
		t.Fatal(err)
	}
	return fence, frozenAt.UTC()
}

type mixedFailoverThaw struct {
	binary, dsn, reviewer, signature string
	generation                       int64
	proof                            []byte
}

func reviewMixedFailoverThaw(t *testing.T, binary, dsn string, receiver pitrEventReceiver, admissions mixedFailoverAdmissions,
	fence operations.RecoveryFence, confirmed, applying string,
) mixedFailoverThaw {
	t.Helper()
	document := map[string]any{
		"version": 1, "generation": fence.Generation, "freeze_evidence_ref": fence.FreezeEvidence,
		"evidence_ref": mixedFailoverThawRef, "cutoff_at": fence.CutoffAt, "coverage_from": admissions.from,
		"require_archive_resource_binding": true,
		"outcomes": []map[string]string{
			{"operation_id": confirmed, "tenant": "tenant", "project": "project", "status": "succeeded"},
			{"operation_id": applying, "tenant": "tenant", "project": "project", "status": "succeeded"},
		},
	}
	version := operations.RecoveryProofVersion
	client := bytes.TrimSpace(admissions.client.output)
	if admissions.reconciliation != nil {
		version = operations.RecoveryProofReconciliationVersion
		document["reconciliations"] = []map[string]string{{
			"workload": string(admissions.client.input), "client_report": string(admissions.client.output),
			"reconciliation": string(admissions.reconciliation),
		}}
	}
	review := marshalReclaimReleaseJSON(t, document)
	if admissions.reconciliation == nil {
		// 保留受理报告对象原文，包含对象内部空白及字段顺序。
		review = bytes.Join([][]byte{bytes.TrimSuffix(review, []byte("}")), []byte(`,"client_reports":[`), client, []byte("]}")}, nil)
	}
	var draft bytes.Buffer
	if err := commands.RunAdmissionArchiveProof(t.Context(), delivery.NewAdmissionArchive(receiver.db), pitrArchiveSource,
		bytes.NewReader(review), &draft); err != nil {
		t.Fatalf("独立归档无法生成恢复证明: %v", err)
	}
	var proof operations.RecoveryProof
	if err := json.Unmarshal(draft.Bytes(), &proof); err != nil || proof.Validate() != nil ||
		proof.Version != version || proof.Generation != fence.Generation || len(proof.ExpectedOperations) != 2 {
		t.Fatalf("恢复证明未绑定原始受理报告和两个目标: %v %s", err, draft.Bytes())
	}
	if admissions.reconciliation == nil {
		clientDigest := sha256.Sum256(client)
		if len(proof.ClientReportSHA256) != 1 || proof.ClientReportSHA256[0] != hex.EncodeToString(clientDigest[:]) {
			t.Fatal("第 3 版恢复证明未绑定客户端报告原文")
		}
	} else {
		readbackDigest := sha256.Sum256(admissions.reconciliation)
		if len(proof.AdmissionReconciliationSHA256) != 1 || proof.AdmissionReconciliationSHA256[0] != hex.EncodeToString(readbackDigest[:]) ||
			len(proof.ClientReportSHA256) != 0 {
			t.Fatal("第 4 版解冻证明未绑定原始回查报告")
		}
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	result := mixedFailoverThaw{binary: binary, dsn: dsn, generation: fence.Generation,
		reviewer: filepath.Join(dir, "reviewer.pub"), signature: filepath.Join(dir, "reviewer.sig"), proof: draft.Bytes()}
	if err := os.WriteFile(result.reviewer, []byte(hex.EncodeToString(pub)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(result.signature, ed25519.Sign(key, result.proof), 0600); err != nil {
		t.Fatal(err)
	}
	return result
}

func (r mixedFailoverThaw) preview(t *testing.T) operations.RecoveryPreview {
	t.Helper()
	data, err := runMixedRecovery(t.Context(), r.binary, r.dsn, r.reviewer, r.proof, "preview", "--signature", r.signature)
	var preview operations.RecoveryPreview
	if decodeErr := json.Unmarshal(data, &preview); err != nil || decodeErr != nil ||
		!preview.Fence.Frozen || preview.Fence.Generation != r.generation {
		t.Fatalf("新主库未回读同一冻结代次: %v %v %s", err, decodeErr, data)
	}
	return preview
}

func (r mixedFailoverThaw) apply(ctx context.Context) ([]byte, error) {
	return runMixedRecovery(ctx, r.binary, r.dsn, r.reviewer, r.proof, "thaw", strconv.FormatInt(r.generation, 10),
		mixedFailoverFreezeRef, mixedFailoverThawRef, "--signature", r.signature)
}

func (r mixedFailoverThaw) assertBlocked(t *testing.T, pending string) {
	t.Helper()
	preview := r.preview(t)
	if preview.ReadyToThaw || preview.Counts["matched"] != 1 || len(preview.Findings) != 1 ||
		preview.Findings[0].ID != pending || preview.Findings[0].State != "pending_readback" {
		t.Fatalf("云端回查前应保留在途差异: %+v", preview)
	}
	data, err := r.apply(t.Context())
	if err == nil || !strings.Contains(err.Error(), operations.ErrRecoveryUnresolved.Error()) || len(data) != 0 {
		t.Fatalf("已签名的证明也不得提前解除冻结: %v %s", err, data)
	}
}

func (r mixedFailoverThaw) commit(t *testing.T, api rolloutAPI) time.Time {
	t.Helper()
	if report := r.preview(t); !report.ReadyToThaw || report.Counts["matched"] != 2 || len(report.Findings) != 0 {
		t.Fatalf("只读结算后未核实两个原操作: %+v", report)
	}
	data, err := r.apply(t.Context())
	var state operations.RecoveryFence
	digest := sha256.Sum256(r.proof)
	if decodeErr := json.Unmarshal(data, &state); err != nil || decodeErr != nil || state.Frozen || state.Generation != r.generation ||
		state.ThawEvidence != mixedFailoverThawRef || state.ThawProofSHA256 != hex.EncodeToString(digest[:]) ||
		state.VerifiedOperations == nil || *state.VerifiedOperations != 2 {
		t.Fatalf("恢复库未提交这份独立签名的解冻证明: %v %v %s", err, decodeErr, data)
	}
	snapshot := decodeRollout[operations.ProjectRolloutSnapshot](t, api, http.MethodGet, rolloutProject+"/"+operationhttp.ProjectRolloutPath,
		"", nil, http.StatusOK)
	if snapshot.Validate() != nil || snapshot.Recovery == nil || snapshot.Recovery.Frozen || snapshot.Recovery.Generation != r.generation ||
		snapshot.ThawProofSHA256 != state.ThawProofSHA256 {
		t.Fatalf("在线 API 快照应返回已提交的解冻证明: %+v", snapshot)
	}
	return snapshot.Recovery.ThawedAt.UTC()
}

func assertMixedFailoverFrozenTask(t *testing.T, db *sql.DB, worker, id string) {
	t.Helper()
	pitrWait(t, "normal Worker polling a frozen queue", func(ctx context.Context) (bool, error) {
		var observed bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND state='idle' AND lower(query)='commit'
		)`, worker).Scan(&observed)
		return observed, err
	})
	assertUnclaimedRolloutTask(t, db, id, true)
}

func runMixedRecovery(ctx context.Context, binary, dsn, keyFile string, input []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, append([]string{"operation-recovery"}, args...)...)
	cmd.Env = append(rolloutProcessEnv(dsn, ""), commands.RecoveryReviewerKeyFile+"="+keyFile)
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return output, fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
	}
	return output, err
}
