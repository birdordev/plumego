package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func checkBucketVersioningGuardEvent(t *testing.T, db *sql.DB, op operations.Operation, expected string) operations.OperationEvent {
	t.Helper()
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	page, err := operations.NewStore(db).Events(t.Context(), bucketVersionActor, scope, op.ID, operations.EventCursor{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if op.OutcomeReason != expected || op.ProviderRequestID != "" || page.HasMore || len(page.Events) != 3 ||
		page.Events[0].Status != "awaiting_approval" || page.Events[1].Status != "queued" || page.Events[2].Status != "failed" {
		t.Fatalf("版本控制未在派发前以 %s 拒绝，实际原因=%s，事件=%+v", expected, op.OutcomeReason, page.Events)
	}
	final := page.Events[2]
	if expected == operations.BucketVersioningRetentionProtected || expected == operations.BucketVersioningReplicationProtected {
		want := operations.OperationEventPreflightEvidence{OutcomeReason: expected, WorkerRevision: bucketMutationFixtureRevision}
		if final.PreflightEvidence == nil || *final.PreflightEvidence != want || final.CursorFingerprint != final.CursorFingerprintFor(op.ID) {
			t.Fatalf("保护终态缺少构建证据：%+v", final)
		}
	} else if final.PreflightEvidence != nil {
		t.Fatalf("未核验的状态生成了签名证据：%+v", final)
	}
	return final
}

func checkBucketVersioningGuardRelease(t *testing.T, db *sql.DB, server *httptest.Server, vendor string,
	successful operations.Operation, successEvidence operations.BucketSettingEvidenceReport,
	blocked operations.Operation, event operations.OperationEvent,
) {
	t.Helper()
	ctx := t.Context()
	var until time.Time
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&until); err != nil {
		t.Fatal(err)
	}
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	marshal := func(value any) []byte {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	protocol := operations.BucketSettingEvidenceProtocol(vendor)
	const successName, blockName = "enable-versioning", "versioning-preflight-block"
	approvedCase := func(name string, op operations.Operation, requireBlock bool) map[string]any {
		setting := struct {
			operations.BucketSettingEvidenceIntent
			Receipt                 string `json:"receipt"`
			RequireRetentionBlock   bool   `json:"require_retention_block,omitempty"`
			RequireReplicationBlock bool   `json:"require_replication_block,omitempty"`
		}{BucketSettingEvidenceIntent: op.BucketSettingEvidenceIntent(), Receipt: "native"}
		if requireBlock {
			setting.Receipt = "absent"
			setting.RequireRetentionBlock = op.OutcomeReason == operations.BucketVersioningRetentionProtected
			setting.RequireReplicationBlock = op.OutcomeReason == operations.BucketVersioningReplicationProtected
		}
		return map[string]any{"name": name, "provider": vendor, "account": op.Account, "region": op.Region, "action": op.Action,
			"expected_status": op.Status, "provider_api_version": protocol, "expect_no_dispatch": requireBlock,
			"target": releaseTargetFixture{AssetID: op.AssetID, ResourceKind: op.ResourceKind}, "bucket_setting": setting}
	}
	approved := map[string]any{"version": 1, "revision": bucketMutationFixtureRevision, "environment": "tls-fixture",
		"from": successful.CreatedAt, "until": until, "tenant": "tenant", "project": "project", "api_base": server.URL,
		"reviewer_public_key": hex.EncodeToString(public), "require_api_revision": true, "require_worker_revision": true,
		"cases": []any{approvedCase(successName, successful, false), approvedCase(blockName, blocked, true)}}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	policy := write("policy.json", marshal(approved))
	write("load.json", []byte(`{"providers":1,"operations":2}`))
	write("rollback.json", []byte(`{"fixture":"no live resources"}`))
	// Go 测试程序没有干净候选构建的元数据。其余字段来自真实账本和厂商只读采证。
	successEvidence.BuildRevision = bucketMutationFixtureRevision
	write("readback.json", marshal(successEvidence))
	write("blocked.json", marshal(event))
	draftCase := func(name, raw string, op operations.Operation) map[string]any {
		return map[string]any{"name": name, "operation_id": op.ID, "provider_api_version": protocol,
			"load_profile": map[string]string{"path": "load.json"}, "rollback": map[string]string{"path": "rollback.json"},
			"raw_result": map[string]string{"path": raw},
			"failures":   map[string]int{"cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0, "duplicate_effects": 0, "stale_writer_success": 0}}
	}
	draft := marshal(map[string]any{"version": 1,
		"cases": []any{draftCase(successName, "readback.json", successful), draftCase(blockName, "blocked.json", blocked)}})
	var prepared bytes.Buffer
	prepareArgs := []string{"prepare-release-evidence", "tenant", "project", "--policy", policy, "--artifacts", dir}
	if err := commands.RunOperationsClient(ctx, prepareArgs, server.URL, bucketVersionActor, bytes.NewReader(draft), &prepared,
		server.Client().Transport); err != nil {
		t.Fatalf("真实账本中的版本控制保护事件未通过待签核验：%v", err)
	}
	signature := write("evidence.sig", ed25519.Sign(key, prepared.Bytes()))
	var verified bytes.Buffer
	verifyArgs := []string{"verify-release", "tenant", "project", "--policy", policy, "--artifacts", dir, "--signature", signature}
	err = commands.RunOperationsClient(ctx, verifyArgs, server.URL, bucketVersionActor, &prepared, &verified, server.Client().Transport)
	var report struct {
		Passed bool `json:"passed"`
	}
	if json.Unmarshal(verified.Bytes(), &report) != nil || err != nil || !report.Passed {
		t.Fatalf("真实账本中的版本控制保护事件未通过签名验收，报告=%s，错误=%v", &verified, err)
	}
}
