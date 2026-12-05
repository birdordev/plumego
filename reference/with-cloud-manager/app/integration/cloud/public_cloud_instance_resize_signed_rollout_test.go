package cloudtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	cloudservice "with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

type resizeRolloutCaseFixture struct {
	provider *instanceResizeFixture
	client   *publiccloud.Client
	target   cloudservice.ResizeReceiptCaptureTarget
}

func TestAcceptancePriorityCloudResizeSignedRollout(t *testing.T) {
	db := dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	project := identity.Scope{Tenant: "tenant", Project: "project"}
	cases := seedResizeRolloutCases(t, db, project)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, instanceResizeWorkerRevision)
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	archive := reclaimReleaseArchive{dir: t.TempDir()}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	from := time.Now().UTC().Truncate(time.Microsecond)
	until := from.Add(40 * time.Second)
	var approved []map[string]any
	for i := range cases {
		target := &cases[i].target
		target.From, target.Until = from, until
		approved = append(approved, resizeCapturePolicyCase(*target))
	}
	policy := archive.write(t, "policy.json", marshalReclaimReleaseJSON(t, map[string]any{
		"version": 1, "revision": instanceResizeWorkerRevision, "environment": "three-cloud-resize-fixture",
		"tenant": project.Tenant, "project": project.Project, "api_base": server.URL, "from": from, "until": until,
		"reviewer_public_key": hex.EncodeToString(public), "require_api_revision": true, "require_worker_revision": true,
		"require_rollout_coverage": true, "cases": approved,
	}))
	policyPath := filepath.Join(archive.dir, policy["path"])
	run := func(input []byte, args ...string) ([]byte, error) {
		var out bytes.Buffer
		err := commands.RunOperationsClient(t.Context(), args, server.URL, instanceResizeReviewer,
			bytes.NewReader(input), &out, server.Client().Transport)
		return out.Bytes(), err
	}
	plan, err := run(nil, "check-release-plan", project.Tenant, project.Project, "--policy", policyPath)
	var planReport struct {
		Passed    bool `json:"passed"`
		Planned   int  `json:"planned_rules"`
		Enabled   int  `json:"enabled_rules"`
		Candidate bool `json:"api_revision_verified"`
	}
	if decodeErr := json.Unmarshal(plan, &planReport); err != nil || decodeErr != nil || !planReport.Passed ||
		!planReport.Candidate || planReport.Planned != 3 || planReport.Enabled != 3 {
		t.Fatalf("三云放量计划未核对到三条规则: %s (%v, %v)", plan, err, decodeErr)
	}
	var selected []map[string]any
	for i := range cases {
		c := &cases[i]
		c.target.PolicySHA256 = policy["sha256"]
		trace := submitAndCaptureResizeRolloutCase(t, db, project, c)
		result, err := run(trace, "build-resize-evidence", project.Tenant, project.Project, "--policy", policyPath, "--case", c.target.Case)
		if err != nil || len(result) == 0 || bytes.Contains(result, []byte(c.provider.resizeReceipt())) {
			t.Fatalf("用例 %s 未生成脱敏的放量证据: %v", c.target.Case, err)
		}
		selected = append(selected, resizeRolloutSelection(t, archive, c, result))
	}
	// 等批准窗口结束，再依赖主库时间核对完整窗口里的放量证据。
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	input := marshalReclaimReleaseJSON(t, map[string]any{"version": 1, "cases": selected})
	flags := []string{project.Tenant, project.Project, "--policy", policyPath, "--artifacts", archive.dir}
	prepare := append([]string{"prepare-release-evidence"}, flags...)
	draft, err := run(input, prepare...)
	if err != nil {
		t.Fatalf("三云联合待签归档失败: %v", err)
	}
	signature := archive.write(t, "evidence.sig", ed25519.Sign(private, draft))
	verify := append([]string{"verify-release"}, flags...)
	verify = append(verify, "--signature", filepath.Join(archive.dir, signature["path"]))
	report, err := run(draft, verify...)
	assertResizeRollout(t, report, err, cases, "")

	pitrExec(t, db, `UPDATE cmp_account_operation_rollouts SET revision=revision+1 WHERE (tenant_id,account_id)=($1,$2)`,
		project.Tenant, provider.AlibabaECS)
	report, err = run(draft, verify...)
	assertResizeRollout(t, report, err, cases, provider.AlibabaECS)
	if rejected, err := run(input, prepare...); err == nil || len(rejected) != 0 || !strings.Contains(err.Error(), "rollout_revision_unverified") {
		t.Fatalf("旧规则代次仍能生成待签归档: %v", err)
	}
}

func seedResizeRolloutCases(t *testing.T, db *sql.DB, project identity.Scope) []resizeRolloutCaseFixture {
	t.Helper()
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: provider.TencentCVM, region: "ap-guangzhou", volume: "seed-disk",
		id: "seed-snapshot", class: "standard"}, "100000000001", instanceResizeActor, instanceResizeReviewer)
	assets := inventory.NewStore(db)
	var cases []resizeRolloutCaseFixture
	for _, vendor := range []struct{ provider, account, region, native, audit, from, to string }{
		{provider.TencentCVM, "100000000001", "ap-guangzhou", "ins-native", "ins-audit", "S5.MEDIUM4", "S5.LARGE8"},
		{provider.AlibabaECS, "1000000000000002", "cn-hangzhou", "i-native", "i-audit", "ecs.g6.large", "ecs.g6.xlarge"},
		{provider.HuaweiECS, "1234567890abcdef1234567890abcdef", "cn-north-4", "30000000-0000-4000-8000-000000000010",
			"30000000-0000-4000-8000-000000000011", "c6.large.2", "c6.xlarge.2"},
	} {
		var readers resizeRolloutInventory
		for _, expected := range []struct{ source, id string }{{"native", vendor.native}, {"audit", vendor.audit}} {
			f := &instanceResizeFixture{vpcCreationFixture: vpcCreationFixture{vendor: vendor.provider, account: vendor.account, region: vendor.region},
				id: expected.id, original: vendor.from, target: vendor.to, receiptID: "fixture-resize-" + expected.source}
			client := resizeCaptureFixtureClient(t, f)
			readers = append(readers, client)
			cases = append(cases, resizeRolloutCaseFixture{provider: f, client: client, target: cloudservice.ResizeReceiptCaptureTarget{
				Tenant: project.Tenant, Project: project.Project, Case: vendor.provider + "-" + expected.source, Provider: vendor.provider,
				Account: vendor.provider, Region: vendor.region, ProviderVersion: publiccloud.InstanceResizeAPIVersion(vendor.provider), ReceiptSource: expected.source,
				Change: provider.InstanceResize{ID: expected.id, CurrentType: vendor.from, TargetType: vendor.to, AcceptAutoStart: vendor.provider == provider.TencentCVM},
			}})
		}
		pitrExec(t, db, `INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
			VALUES ($1,$2,$3,$2,$4,$5,'write_enabled') ON CONFLICT (tenant_id,account_id) DO NOTHING`,
			project.Tenant, vendor.provider, project.Project, "fixture/resize-rollout/"+vendor.provider, readers[0].Identity())
		pitrExec(t, db, `INSERT INTO cmp_account_operation_rollouts(tenant_id,account_id,revision,rules)
			VALUES ($1,$2,1,jsonb_build_array(jsonb_build_object('region',$3::text,'action','resize-instance')))`, project.Tenant, vendor.provider, vendor.region)
		key := inventory.Key{Tenant: project.Tenant, Account: vendor.provider, Region: vendor.region, Kind: provider.Instance}
		claim, err := assets.ClaimWithCredentialRevision(t.Context(), key, time.Minute, 1)
		if err != nil {
			t.Fatal(err)
		}
		if _, done, err := assets.ScanPage(t.Context(), claim, readers); err != nil || !done {
			t.Fatalf("%s 未提交两个独立实例的盘点: %t %v", vendor.provider, done, err)
		}
	}
	return cases
}

type resizeRolloutInventory []*publiccloud.Client

func (readers resizeRolloutInventory) Discover(ctx context.Context, scope provider.Scope, cursor string) (provider.Page, error) {
	var combined provider.Page
	for _, reader := range readers {
		page, err := reader.Discover(ctx, scope, cursor)
		if err != nil {
			return provider.Page{}, err
		}
		if page.Next != "" || len(page.Objects) != 1 {
			return provider.Page{}, errors.New("resize fixture did not return exactly one complete instance")
		}
		combined.Objects = append(combined.Objects, page.Objects...)
	}
	return combined, nil
}

func submitAndCaptureResizeRolloutCase(t *testing.T, db *sql.DB, project identity.Scope, c *resizeRolloutCaseFixture) []byte {
	t.Helper()
	ctx, ops := t.Context(), operations.NewStore(db)
	target := &c.target
	change := target.Change
	op, err := ops.SubmitInstanceResize(ctx, instanceResizeActor, project, target.Case, 1, operations.InstanceResizeInput{
		Account: target.Account, Region: target.Region, AssetID: change.ID, CurrentType: change.CurrentType, TargetType: change.TargetType,
		AcceptAutoStart: change.AcceptAutoStart,
	})
	if err != nil {
		t.Fatalf("%s 未受理: %v", target.Case, err)
	}
	if _, err := ops.Approve(ctx, instanceResizeReviewer, project, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatalf("%s 未获批准: %v", target.Case, err)
	}
	target.Operation = op.ID
	trace := captureFixtureResize(t, db, c.client, *target)
	if c.provider.sends.Load() != 1 || (c.provider.auditReads.Load() > 0) != (target.ReceiptSource == "audit") {
		t.Fatalf("%s 未按批准的路径完成单次派发", target.Case)
	}
	return trace
}

func resizeRolloutSelection(t *testing.T, archive reclaimReleaseArchive, c *resizeRolloutCaseFixture, result []byte) map[string]any {
	t.Helper()
	target := c.target
	load := map[string]any{"asset_id": target.Change.ID, "provider_writes": c.provider.sends.Load(), "audit_reads": c.provider.auditReads.Load()}
	rollback := map[string]any{"asset_id": target.Change.ID, "restore_type": target.Change.CurrentType, "expected_type": target.Change.TargetType}
	return map[string]any{
		"name": target.Case, "operation_id": target.Operation, "asset_id": target.Change.ID, "provider_api_version": target.ProviderVersion,
		"load_profile": archive.write(t, target.Case+"-load.json", marshalReclaimReleaseJSON(t, load)),
		"raw_result":   archive.write(t, target.Case+"-result.json", result),
		"rollback":     archive.write(t, target.Case+"-rollback.json", marshalReclaimReleaseJSON(t, rollback)),
		"failures":     map[string]int{"cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0, "duplicate_effects": 0, "stale_writer_success": 0},
	}
}

func assertResizeRollout(t *testing.T, raw []byte, runErr error, cases []resizeRolloutCaseFixture, staleAccount string) {
	t.Helper()
	var report struct {
		Passed bool `json:"passed"`
		Cases  []struct {
			Operation string `json:"operation_id"`
			Passed    bool   `json:"passed"`
		} `json:"cases"`
		Rollout *struct {
			Passed bool                             `json:"passed"`
			Issues []struct{ Account, Code string } `json:"issues"`
		} `json:"rollout_coverage"`
	}
	passed := staleAccount == ""
	if err := json.Unmarshal(raw, &report); err != nil || report.Passed != passed || (runErr == nil) != passed ||
		len(report.Cases) != len(cases) || report.Rollout == nil || report.Rollout.Passed != passed {
		t.Fatalf("三云签名覆盖结果不符: %s，错误 %v，解析 %v", raw, runErr, err)
	}
	for i, c := range cases {
		if report.Cases[i].Operation != c.target.Operation || !report.Cases[i].Passed {
			t.Fatalf("%s 未与实际结案操作绑定: %+v", c.target.Case, report.Cases[i])
		}
	}
	if !passed && (len(report.Rollout.Issues) != 1 || report.Rollout.Issues[0].Account != staleAccount ||
		report.Rollout.Issues[0].Code != "rollout_revision_unverified") {
		t.Fatalf("放量换代未定位到失效账号: %+v", report.Rollout.Issues)
	}
}
