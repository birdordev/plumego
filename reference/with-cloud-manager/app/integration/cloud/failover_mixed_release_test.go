package cloudtest

import (
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdordev/plumego/contract"

	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const (
	mixedFailoverConfirmedKey = "failover-confirmed"
	mixedFailoverApplyingKey  = "failover-in-flight"
	mixedFailoverReleaseName  = "mixed-primary-failover"
)

func startMixedFailoverStandbyAPI(t *testing.T, binary, dsn string) rolloutAPI {
	t.Helper()
	reader, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	reader.User = url.User("admission_reader")
	address := rolloutAddress(t)
	env := append(rolloutProcessEnv(dsn, address), "CLOUD_MANAGER_OPERATION_STANDBY_DATABASE_URL="+reader.String())
	stop, logPath := startRolloutProcess(t, binary, "api", env)
	api := rolloutAPI{address: address, logPath: logPath, credential: pitrServiceToken,
		client: &http.Client{Timeout: 3 * time.Second}, stop: stop}
	api.waitProbe(t, "/healthz", http.StatusOK)
	t.Cleanup(api.client.CloseIdleConnections)
	return api
}

type mixedFailoverAdmissions struct {
	client         workerLossAdmissions
	from, until    time.Time
	reconciliation []byte
}

func measureMixedFailoverAdmissions(t *testing.T, binary, revision string, api rolloutAPI, target rolloutPowerTarget, dropReceipt bool,
) mixedFailoverAdmissions {
	t.Helper()
	const secondOffsetMS, duration = 18000, 20
	from := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	request := func(asset, key string) map[string]any {
		body := operations.Input{Account: target.provider, Region: target.region, AssetID: asset, Action: "start"}
		return map[string]any{"case": "start", "command": "submit", "idempotency_key": key, "if_match": 1, "body": body,
			"expected_operations": []map[string]string{{"account": body.Account, "region": body.Region, "asset_id": asset,
				"action": body.Action, "resource_kind": "instance"}}}
	}
	input := marshalReclaimReleaseJSON(t, map[string]any{
		"api_base": "http://" + api.address, "api_revision": revision, "tenant": "tenant", "project": "project",
		"start_at": from, "duration_seconds": duration, "requests_per_second": 1, "workers": 1,
		"arrival_offsets_ms": []int{0, secondOffsetMS}, "cases": []map[string]any{{"name": "start", "maximum_p95_ms": 3000}},
		"requests": []map[string]any{request(target.parked, mixedFailoverConfirmedKey), request(target.instance, mixedFailoverApplyingKey)},
	})
	output, err := runWorkerLossClient(t.Context(), binary, api, input, "operations", "measure-admission", "tenant", "project")
	if (err != nil) != dropReceipt || len(output) == 0 {
		t.Fatalf("切换前受理采集结果不符: drop=%t %v %s", dropReceipt, err, output)
	}
	if dropReceipt {
		var report struct {
			Samples []struct {
				State string `json:"state"`
			} `json:"samples"`
		}
		if err := json.Unmarshal(output, &report); err != nil || len(report.Samples) != 2 ||
			report.Samples[0].State != "accepted" || report.Samples[1].State != "unknown" {
			t.Fatalf("故障前必须采到一笔已确认受理和一笔响应断连: %v %s", err, output)
		}
	}
	return mixedFailoverAdmissions{from: from, until: from.Add(duration * time.Second), client: workerLossAdmissions{input: input, output: output}}
}

func readMixedFailoverArchive(t *testing.T, receiver pitrEventReceiver, admissions mixedFailoverAdmissions,
	confirmed, applying string,
) delivery.AdmissionExport {
	t.Helper()
	archive, err := delivery.NewAdmissionArchive(receiver.db).Export(t.Context(), pitrArchiveSource, admissions.from, admissions.until)
	if err != nil || len(archive.Receipts) != 2 {
		t.Fatalf("停旧主前须从独立库取回两笔首次受理: %v", err)
	}
	for i, id := range []string{confirmed, applying} {
		receipt := archive.Receipts[i]
		if receipt.OperationID != id || receipt.ConfirmedAt == nil || receipt.SchemaVersion != 2 || receipt.AssetID == nil {
			t.Fatalf("故障前归档缺少操作 %s 的完整受理: %+v", id, receipt)
		}
	}
	return archive
}

func mixedFailoverReplayPoint(t *testing.T, replica *sql.DB, confirmed, dispatch time.Time) time.Time {
	t.Helper()
	var point time.Time
	if err := replica.QueryRowContext(t.Context(), `SELECT pg_last_xact_replay_timestamp() WHERE pg_is_in_recovery()`).Scan(&point); err != nil ||
		point.Before(confirmed) || point.Before(dispatch) {
		t.Fatalf("备库 WAL 重放点尚未覆盖两笔操作: %s (%v)", point, err)
	}
	return point.UTC()
}

func assertMixedReplayWithoutStandby(t *testing.T, api rolloutAPI, target rolloutPowerTarget) {
	t.Helper()
	body := marshalReclaimReleaseJSON(t, operations.Input{Account: target.provider, Region: target.region, AssetID: target.parked, Action: "start"})
	status, raw, err := api.request(t.Context(), http.MethodPost, rolloutOperations, mixedFailoverConfirmedKey, body)
	if err != nil || status != http.StatusServiceUnavailable ||
		checkFailoverError(raw, contract.CodeUnavailable, "operation standby receipt is unavailable") != nil {
		t.Fatalf("只有新主可写时，同键重放仍须等待备库核验: HTTP %d %v %s", status, err, raw)
	}
}

type mixedFailoverMaterial struct {
	admissions  mixedFailoverAdmissions
	archived    delivery.AdmissionExport
	manifest    delivery.ReceiptManifest
	reconcile   delivery.Reconciliation
	operations  [2]operations.Operation
	thaw        []byte
	loadProfile []byte
}

type mixedFailoverTimeline struct {
	frozen, point, disrupted, fenced, writable, ready, settled, thawed time.Time
	confirmed, dispatch, terminal                                      workerLossEventAnchor
}

func captureMixedFailoverRelease(t *testing.T, api rolloutAPI, writer *sql.DB, receiver pitrEventReceiver,
	admissions mixedFailoverAdmissions, archived delivery.AdmissionExport, confirmed, recovered string,
) mixedFailoverMaterial {
	t.Helper()
	receiver.publish(t, writer)
	manifest := receiver.receiptManifest(t)
	manifest.Coverage = &delivery.ReceiptCoverage{From: admissions.from, Until: capacityDatabaseTime(t, writer).UTC()}
	manifest.ExpectedEffects = []delivery.ExpectedTerminalEffect{{OperationID: confirmed, Status: "succeeded"}, {OperationID: recovered, Status: "succeeded"}}
	report, err := delivery.NewStore(writer).ReconcileTerminalReceipts(t.Context(), receiver.destination, manifest)
	if err != nil || !report.Clean || len(report.Items) != 2 || len(report.ExpectedEffects) != 2 {
		t.Fatalf("解冻前新主库未与独立终态回执对账: %v %+v", err, report)
	}
	for _, item := range report.Items {
		if item.State != "matched" {
			t.Fatalf("切换导致终态回执身份变化: %+v", item)
		}
	}
	var ops [2]operations.Operation
	for i, id := range []string{confirmed, recovered} {
		ops[i] = decodeRollout[operations.Operation](t, api, http.MethodGet, rolloutOperations+"/"+id, "", nil, http.StatusOK)
		if !ops[i].CreatedAt.Equal(archived.Receipts[i].AcceptedAt) || ops[i].ID != archived.Receipts[i].OperationID {
			t.Fatalf("新主库改变故障前的受理身份或时间: %s", id)
		}
	}
	return mixedFailoverMaterial{admissions: admissions, archived: archived, manifest: manifest, reconcile: report, operations: ops}
}

func checkMixedFailoverRelease(t *testing.T, binary, revision string, api rolloutAPI, target rolloutPowerTarget,
	m mixedFailoverMaterial, timeline mixedFailoverTimeline,
) {
	t.Helper()
	withReadback := m.admissions.reconciliation != nil
	issues := []string{"", "recovery_admission_coverage_failed", "recovery_live_thaw_mismatch", "recovery_live_freeze_mismatch"}
	if withReadback {
		issues = []string{"", "recovery_thaw_reconciliation_mismatch", "recovery_admission_reconciliation_archive_mismatch"}
	}
	for _, issue := range issues {
		args, evidence, key := mixedFailoverSignedFixture(t, api, m, revision, target, timeline, issue)
		prepare := append([]string{"operations", "prepare-release-evidence"}, args[1:7]...)
		draft, err := runWorkerLossClient(t.Context(), binary, api, evidence, prepare...)
		if issue != "" {
			if err == nil || len(draft) != 0 || !strings.Contains(err.Error(), issue) {
				t.Fatalf("无效恢复证据应因 %s 拒绝生成草稿: %v %s", issue, err, draft)
			}
		} else {
			if err != nil || len(draft) == 0 {
				t.Fatalf("故障前已归档的回执未生成草稿: %v %s", err, draft)
			}
			evidence = draft
		}
		if err := os.WriteFile(args[len(args)-1], ed25519.Sign(key, evidence), 0600); err != nil {
			t.Fatal(err)
		}
		output, err := runWorkerLossClient(t.Context(), binary, api, evidence, append([]string{"operations"}, args...)...)
		assertMixedFailoverReleaseReport(t, output, err, issue, withReadback)
	}
}

func mixedFailoverSignedFixture(t *testing.T, api rolloutAPI, m mixedFailoverMaterial, revision string, target rolloutPowerTarget,
	tl mixedFailoverTimeline, issue string,
) ([]string, []byte, ed25519.PrivateKey) {
	t.Helper()
	base := "http://" + api.address
	args, original, key := operationReleaseFixtureWithReviewKey(t, base, target.provider, m.operations[0], m.admissions.from,
		tl.thawed, operationReleaseFixtureOptions{
			Target:               &releaseTargetFixture{AssetID: target.parked, ResourceKind: provider.Instance},
			AdditionalOperations: []releaseOperationFixture{{Provider: target.provider, Operation: m.operations[1]}},
		})
	var signed map[string]json.RawMessage
	var policy map[string]json.RawMessage
	var cases []map[string]json.RawMessage
	policyRaw, err := os.ReadFile(args[4])
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range []struct {
		input  []byte
		target any
	}{{original, &signed}, {policyRaw, &policy}} {
		if err := json.Unmarshal(data.input, data.target); err != nil {
			t.Fatal(err)
		}
	}
	if err := json.Unmarshal(policy["cases"], &cases); err != nil || len(cases) != 2 {
		t.Fatalf("恢复策略缺少两个操作: %v", err)
	}
	cases[1]["target"] = marshalReclaimReleaseJSON(t, releaseTargetFixture{AssetID: target.instance, ResourceKind: provider.Instance})
	cases[1]["require_receipt_loss_readback"] = json.RawMessage("true")
	policy["cases"] = marshalReclaimReleaseJSON(t, cases)
	policy["revision"] = marshalReclaimReleaseJSON(t, revision)
	policy["require_api_revision"], policy["require_worker_revision"] = json.RawMessage("true"), json.RawMessage("true")
	first, second := m.operations[0].ID, m.operations[1].ID
	ids := []string{first, second}
	slices.Sort(ids)
	expected := fmt.Sprintf("%s\tsucceeded\n%s\tsucceeded\n", ids[0], ids[1])
	recovery := map[string]any{
		"name": mixedFailoverReleaseName, "kind": "failover", "confirmed_case": "start", "recovered_case": "start-" + target.provider,
		"expected_effects_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(expected))), "require_event_continuity": true,
		"require_live_thaw_proof":       true,
		"maximum_recovery_point_lag_ms": 5000, "maximum_api_recovery_ms": 20000, "maximum_reconciliation_ms": 110000,
	}
	admissionPolicy := map[string]any{"source": pitrArchiveSource, "workload_sha256": fmt.Sprintf("%x", sha256.Sum256(m.admissions.client.input))}
	if m.admissions.reconciliation == nil {
		admissionPolicy["require_api_standby_receipt"] = true
		admissionPolicy["require_resource_binding"] = true
		admissionPolicy["require_archive_resource_binding"] = true
		admissionPolicy["require_client_receipt_binding"] = true
		recovery["admission_coverage"] = admissionPolicy
	} else {
		recovery["admission_reconciliation"] = admissionPolicy
	}
	policy["recovery"] = marshalReclaimReleaseJSON(t, []map[string]any{recovery})
	policyRaw = marshalReclaimReleaseJSON(t, policy)
	if err := os.WriteFile(args[4], policyRaw, 0600); err != nil {
		t.Fatal(err)
	}
	signed["policy_sha256"] = marshalReclaimReleaseJSON(t, fmt.Sprintf("%x", sha256.Sum256(policyRaw)))
	artifact := func(name string, raw []byte) map[string]string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(args[6], name), raw, 0600); err != nil {
			t.Fatal(err)
		}
		return map[string]string{"path": name, "sha256": fmt.Sprintf("%x", sha256.Sum256(raw))}
	}
	if m.loadProfile != nil {
		var signedCases []map[string]json.RawMessage
		if err := json.Unmarshal(signed["cases"], &signedCases); err != nil || len(signedCases) != 2 {
			t.Fatalf("容量证据缺少两笔签名操作: %v", err)
		}
		load := marshalReclaimReleaseJSON(t, artifact("failover-capacity-load.json", m.loadProfile))
		for _, approved := range signedCases {
			approved["load_profile"] = load
		}
		signed["cases"] = marshalReclaimReleaseJSON(t, signedCases)
	}
	archived := m.archived
	switch issue {
	case "recovery_admission_coverage_failed":
		archived.Receipts = slices.Clone(archived.Receipts)
		archived.Receipts[1].ConfirmedAt = new(tl.disrupted.Add(time.Millisecond))
	case "recovery_admission_reconciliation_archive_mismatch":
		archived.Receipts = slices.Clone(archived.Receipts)
		archived.Receipts[1].ConfirmedAt = new(tl.thawed.Add(time.Millisecond))
	}
	proof := m.thaw
	if issue == "recovery_live_thaw_mismatch" {
		proof = append([]byte{'\n'}, proof...)
	}
	if issue == "recovery_live_freeze_mismatch" {
		tl.frozen = tl.frozen.Add(-time.Microsecond)
	}
	stamps := marshalReclaimReleaseJSON(t, map[string]any{
		"version": 1, "name": mixedFailoverReleaseName, "kind": "failover", "revision": revision, "environment": "tls-fixture",
		"tenant": "tenant", "project": "project", "provider": target.provider, "account": target.provider, "region": target.region,
		"confirmed_operation": first, "recovered_operation": second, "writes_frozen_at": tl.frozen,
		"recovery_point_at": tl.point, "disrupted_at": tl.disrupted, "source_fenced_at": tl.fenced, "target_writable_at": tl.writable,
		"api_ready_at": tl.ready, "cloud_reconciled_at": tl.settled, "writes_resumed_at": tl.thawed,
		"event_continuity": map[string]workerLossEventAnchor{"confirmed_terminal": tl.confirmed, "recovered_dispatch": tl.dispatch, "recovered_terminal": tl.terminal},
		"failures":         map[string]int{"cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0, "duplicate_effects": 0, "stale_writer_success": 0},
	})
	references := map[string]any{"name": mixedFailoverReleaseName,
		"timeline": artifact("failover-timeline.json", stamps), "receipt_manifest": artifact("terminal-receipts.json", marshalReclaimReleaseJSON(t, m.manifest)),
		"receipt_report": artifact("terminal-reconcile.json", marshalReclaimReleaseJSON(t, m.reconcile)),
		"thaw_proof":     artifact("committed-thaw.json", proof),
	}
	admission := map[string]any{"workload": artifact("admission-workload.json", m.admissions.client.input),
		"client_report":  artifact("admission-client.json", m.admissions.client.output),
		"archive_export": artifact("admission-archive.json", marshalReclaimReleaseJSON(t, archived))}
	if readback := m.admissions.reconciliation; readback != nil {
		if issue == "recovery_thaw_reconciliation_mismatch" {
			readback = append([]byte{'\n'}, readback...)
		}
		admission["reconciliation"] = artifact("admission-reconciliation.json", readback)
		references["admission_reconciliation"] = admission
	} else {
		references["admission_coverage"] = admission
	}
	signed["recovery"] = marshalReclaimReleaseJSON(t, []map[string]any{references})
	return args, marshalReclaimReleaseJSON(t, signed), key
}

func assertMixedFailoverReleaseReport(t *testing.T, output []byte, runErr error, issue string, withReadback bool) {
	t.Helper()
	var report struct {
		Passed   bool `json:"passed"`
		Recovery []struct {
			Passed   bool     `json:"passed"`
			Events   bool     `json:"event_continuity_verified"`
			Thaw     *bool    `json:"thaw_proof_verified"`
			Readback *bool    `json:"admission_reconciliation_verified"`
			Issues   []string `json:"issues"`
			Coverage struct {
				Passed bool `json:"passed"`
				Counts struct {
					Confirmed int `json:"confirmed_by_cutoff"`
					Archived  int `json:"archived_by_cutoff"`
					Standby   int `json:"api_standby_receipts_by_cutoff"`
					Matched   int `json:"client_receipts_matched"`
					Late      int `json:"archived_after_cutoff"`
				} `json:"counts"`
			} `json:"admission_coverage"`
		} `json:"recovery"`
	}
	passed := issue == ""
	late := issue == "recovery_admission_coverage_failed"
	if err := json.Unmarshal(output, &report); err != nil || report.Passed != passed || (runErr == nil) != passed || len(report.Recovery) != 1 {
		t.Fatalf("签名恢复报告不符: %v %v %s", runErr, err, output)
	}
	result := report.Recovery[0]
	if result.Passed != passed || result.Thaw == nil || *result.Thaw != passed || !result.Events {
		t.Fatalf("恢复报告未核实解冻证明及事件接续: %s", output)
	}
	if withReadback {
		if result.Readback == nil || *result.Readback != passed || result.Coverage.Passed {
			t.Fatalf("第 4 版恢复报告未按回查和解冻证明核验: %s", output)
		}
		if !passed {
			if !slices.Equal(result.Issues, []string{issue}) {
				t.Fatalf("重新签名后的回查证据应按指定原因拒绝: %s", output)
			}
			t.Logf("re-signed admission readback rejected: %s", issue)
			return
		}
		t.Log("signed failover v4 verified: promoted-primary readback, independent admission archive, live thaw proven")
		return
	}
	counts := result.Coverage.Counts
	if result.Coverage.Passed == late || counts.Confirmed != 2 || counts.Standby != 2 {
		t.Fatalf("恢复报告未核实备库受理及事件接续: %s", output)
	}
	if late {
		if !slices.Equal(result.Issues, []string{issue, "recovery_thaw_client_report_unverified"}) || counts.Late != 1 || counts.Archived != 1 {
			t.Fatalf("重新签名后的迟到回执应单独阻止放行: %s", output)
		}
		t.Logf("re-signed failover admission archive rejected after cutoff: %s", issue)
		return
	}
	if counts.Matched != 2 || counts.Archived != 2 || counts.Late != 0 {
		t.Fatalf("故障前两笔受理应分别关联原回执和新主终态: %s", output)
	}
	if !passed {
		if !slices.Equal(result.Issues, []string{issue}) {
			t.Fatalf("重新签名后的冻结或解冻证据应按指定原因拒绝: %s", output)
		}
		t.Logf("re-signed evidence rejected against the committed recovery fence: %s", issue)
		return
	}
	t.Log("signed failover verified: 2 protected 202 receipts, 2 pre-fault archive confirmations, 2 reconciled provider effects, live thaw proven")
}
