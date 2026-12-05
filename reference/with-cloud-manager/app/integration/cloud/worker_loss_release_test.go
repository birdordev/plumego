package cloudtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type workerLossAdmissions struct {
	input, output []byte
	err           error
}

func startWorkerLossAdmissions(t *testing.T, binary string, api rolloutAPI, target rolloutPowerTarget, revision string,
	from time.Time,
) <-chan workerLossAdmissions {
	t.Helper()
	request := func(asset, key string) map[string]any {
		return map[string]any{"case": "start", "command": "submit", "idempotency_key": key, "if_match": 1,
			"body": operations.Input{Account: target.provider, Region: target.region, AssetID: asset, Action: "start"},
			"expected_operations": []map[string]any{{"account": target.provider, "region": target.region,
				"asset_id": asset, "action": "start", "resource_kind": "instance"}}}
	}
	input := marshalReclaimReleaseJSON(t, map[string]any{
		"api_base": "http://" + api.address, "api_revision": revision, "tenant": "tenant", "project": "project",
		"start_at": from, "duration_seconds": workerLossLoadSeconds, "requests_per_second": 1, "workers": 1,
		"arrival_offsets_ms": []int{0, 8000}, "cases": []map[string]any{{"name": "start", "maximum_p95_ms": 3000}},
		"requests": []map[string]any{request(target.instance, workerLossOriginalKey), request(target.parked, workerLossSurvivorKey)},
	})
	done := make(chan workerLossAdmissions, 1)
	ctx := t.Context()
	go func() {
		output, err := runWorkerLossClient(ctx, binary, api, input, "operations", "measure-admission", "tenant", "project")
		done <- workerLossAdmissions{input: input, output: output, err: err}
	}()
	return done
}

func (a workerLossAdmissions) receiptTimes(t *testing.T, original, survivor string) (time.Time, time.Time) {
	t.Helper()
	var report struct {
		ThresholdMet bool `json:"threshold_met"`
		Samples      []struct {
			IDs    []string   `json:"operation_ids"`
			Status int        `json:"http_status"`
			SentAt *time.Time `json:"sent_at"`
			RTTMS  float64    `json:"http_round_trip_ms"`
		} `json:"samples"`
	}
	if err := json.Unmarshal(a.output, &report); err != nil || !report.ThresholdMet || len(report.Samples) != 2 {
		t.Fatalf("故障窗口未获得两笔独立 HTTP 受理证据: %v %s", err, a.output)
	}
	var observed [2]time.Time
	for i, want := range []string{original, survivor} {
		sample := report.Samples[i]
		if len(sample.IDs) != 1 || sample.IDs[0] != want || sample.Status != http.StatusAccepted || sample.SentAt == nil || sample.RTTMS <= 0 {
			t.Fatalf("第 %d 笔 HTTP 回执与待核验操作不符", i+1)
		}
		observed[i] = sample.SentAt.Add(time.Duration(math.Round(sample.RTTMS * float64(time.Millisecond))))
	}
	return observed[0], observed[1]
}

func readWorkerLossReceipt(t *testing.T, api rolloutAPI, key string) operations.AdmissionReceipt {
	t.Helper()
	return decodeRollout[operations.AdmissionReceipt](t, api, http.MethodGet, rolloutProject+"/operations/by-idempotency-key",
		key, nil, http.StatusOK)
}

func runWorkerLossClient(ctx context.Context, binary string, api rolloutAPI, input []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 125*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(rolloutProcessEnv("", ""), "CLOUD_MANAGER_API_URL=http://"+api.address, "CLOUD_MANAGER_API_TOKEN="+api.credential)
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return output, fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
	}
	return output, err
}

func assertSignedWorkerLossRelease(t *testing.T, binary string, api rolloutAPI, db *sql.DB, archive *signedCapacityReceiptArchive,
	asset workerLossLoadResult, admission workerLossAdmissions, witness workerLossEvidence, from, until time.Time,
) {
	t.Helper()
	peer := api
	peer.credential = signedOverlapPeerToken
	ids := [...]string{witness.LostWorkerOperation, witness.IndependentOperation}
	var ops [2]operations.Operation
	for i, id := range ids {
		path := rolloutOperations + "/" + id
		status, body, err := peer.request(t.Context(), http.MethodGet, path, "", nil)
		if err != nil || (status != http.StatusForbidden && status != http.StatusNotFound) || bytes.Contains(body, []byte(id)) {
			t.Fatalf("另一租户未被拒绝读取目标操作: HTTP %d %v", status, err)
		}
		ops[i] = decodeRollout[operations.Operation](t, api, http.MethodGet, path, "", nil, http.StatusOK)
	}
	var operationCount int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_instance_operations WHERE tenant_id='tenant' AND project_id='project'").
		Scan(&operationCount); err != nil || operationCount != len(ops) {
		t.Fatalf("故障及重试后操作账本应仅有两笔记录: %d %v", operationCount, err)
	}

	capacity := capacityReleaseFixture{From: from, Until: until, WorkerRevision: witness.Revision,
		AssetWorkload: asset.input, AssetReport: asset.output, AdmissionWorkload: admission.input, AdmissionReport: admission.output,
		AdmissionArchiveSource: signedCapacityAdmissionSource, AdmissionArchive: archive.export(t, db, from, until, len(ops)),
		RequireWorkloadAPIRevision: true, RequireOperationResourceBinding: true,
		WorkerLossPlans: []map[string]any{{"name": "natural-expiry", "lost_case": "start", "survivor_case": "start-" + witness.Provider,
			"require_ledger_lease_expiry":  true,
			"maximum_survivor_dispatch_ms": 13000, "maximum_takeover_lag_ms": 5000, "maximum_reconciliation_ms": 5000}}}
	releaseUntil := capacityDatabaseTime(t, db)
	for _, issue := range []string{"", "capacity_worker_loss_timeline_invalid", "capacity_worker_loss_lease_evidence_unverified"} {
		evidence := witness
		switch issue {
		case "capacity_worker_loss_timeline_invalid":
			evidence.OriginalLeaseUntil = witness.TakeoverAt.Add(time.Second)
		case "capacity_worker_loss_lease_evidence_unverified":
			evidence.OriginalLeaseUntil = witness.OriginalLeaseUntil.Add(-time.Millisecond)
		}
		capacity.WorkerLoss = marshalWorkerLossWitness(t, capacity, evidence)
		options := operationReleaseFixtureOptions{Capacity: &capacity, RequireReceiptLossReadback: true,
			Target:               &releaseTargetFixture{AssetID: ops[0].AssetID, ResourceKind: provider.Instance},
			AdditionalOperations: []releaseOperationFixture{{Provider: witness.Provider, Operation: ops[1]}}}
		args, selected, key := operationReleaseFixtureWithReviewKey(t, "http://"+api.address, witness.Provider, ops[0], from, releaseUntil, options)
		checkWorkerLossSignature(t, binary, api, args, selected, key, ids, issue)
	}
}

func marshalWorkerLossWitness(t *testing.T, capacity capacityReleaseFixture, e workerLossEvidence) []byte {
	t.Helper()
	run := map[string]any{"lost_operation": e.LostWorkerOperation, "survivor_operation": e.IndependentOperation,
		"original_effect_at": e.OriginalEffectAt, "kill_requested_at": e.KillRequestedAt, "worker_absent_at": e.WorkerAbsentAt,
		"survivor_effect_at": e.IndependentDispatchAt, "original_lease_until": e.OriginalLeaseUntil, "takeover_at": e.TakeoverAt, "settled_at": e.SettledAt,
		"old_lease_ack_rejected": e.OldLeaseAckRejected, "original_provider_writes": e.OriginalProviderWrites,
		"survivor_provider_writes": e.SurvivorProviderWrites, "recovery_provider_writes": e.RecoveryProviderWrites,
		"failures": map[string]int{"cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0, "duplicate_effects": 0, "stale_writer_success": 0}}
	for name, anchor := range e.EventAnchors {
		run[name] = anchor
	}
	return marshalReclaimReleaseJSON(t, map[string]any{"version": 1, "tenant": "tenant", "project": "project",
		"environment": "tls-fixture", "revision": e.Revision, "from": capacity.From, "until": capacity.Until,
		"admission_report_sha256": fmt.Sprintf("%x", sha256.Sum256(capacity.AdmissionReport)),
		"cases":                   map[string]any{"natural-expiry": run}})
}

func checkWorkerLossSignature(t *testing.T, binary string, api rolloutAPI, args []string, bundle []byte, key ed25519.PrivateKey,
	ids [2]string, issue string,
) {
	t.Helper()
	selection, _ := signedOverlapCapacitySelection(t, bundle)
	prepare := append([]string{"operations", "prepare-release-evidence"}, args[1:7]...)
	draft, err := runWorkerLossClient(t.Context(), binary, api, selection, prepare...)
	if issue == "" {
		if err != nil || len(draft) == 0 {
			t.Fatalf("真实故障证据未生成待签草稿: %v %s", err, draft)
		}
		bundle = draft
	} else if err == nil || len(draft) != 0 || !strings.Contains(err.Error(), issue) {
		t.Fatalf("已变更的租约证据应阻止生成待签草稿: %v %s", err, draft)
	}
	if err := os.WriteFile(args[len(args)-1], ed25519.Sign(key, bundle), 0600); err != nil {
		t.Fatal(err)
	}
	output, err := runWorkerLossClient(t.Context(), binary, api, bundle, append([]string{"operations"}, args...)...)
	var report struct {
		Passed   bool `json:"passed"`
		Capacity struct {
			WorkerLoss []struct {
				Original             string `json:"lost_operation"`
				Survivor             string `json:"survivor_operation"`
				Issue                string `json:"issue"`
				Passed               bool   `json:"passed"`
				SurvivorDispatch     *int64 `json:"survivor_dispatch_ms"`
				TakeoverLag          *int64 `json:"takeover_lag_ms"`
				Reconciliation       *int64 `json:"reconciliation_ms"`
				LedgerExpiryVerified bool   `json:"ledger_lease_expiry_verified"`
			} `json:"worker_loss"`
			AdmissionArchive *struct {
				Passed bool `json:"passed"`
			} `json:"admission_archive"`
		} `json:"capacity"`
	}
	wantPass := issue == ""
	if decodeErr := json.Unmarshal(output, &report); decodeErr != nil || (err == nil) != wantPass ||
		report.Passed != wantPass || len(report.Capacity.WorkerLoss) != 1 ||
		report.Capacity.AdmissionArchive == nil || !report.Capacity.AdmissionArchive.Passed {
		t.Fatalf("发布签名报告未匹配故障及独立归档预期: %v %v %s", err, decodeErr, output)
	}
	result := report.Capacity.WorkerLoss[0]
	if result.Original != ids[0] || result.Survivor != ids[1] || result.Issue != issue || result.Passed != wantPass ||
		result.LedgerExpiryVerified != wantPass {
		t.Fatalf("签名核验未匹配两笔真实操作及预期结果: %+v", result)
	}
	if wantPass {
		if result.SurvivorDispatch == nil || result.TakeoverLag == nil || result.Reconciliation == nil {
			t.Fatalf("发布报告缺少减员时延: %+v", result)
		}
		t.Logf("signed Worker loss verified: survivor dispatch=%dms, takeover lag=%dms, reconciliation=%dms",
			*result.SurvivorDispatch, *result.TakeoverLag, *result.Reconciliation)
	} else {
		t.Logf("re-signed Worker loss rejected: %s", issue)
	}
}
