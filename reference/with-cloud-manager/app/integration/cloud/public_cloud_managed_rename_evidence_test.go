package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

const managedRenameRevision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type managedRenameEvidenceFixture struct {
	vendor, account, region, id string
	token, reviewer, receipt    string
	writes                      *atomic.Int32
	wrongTarget                 *atomic.Bool
}

func checkManagedRenameEvidence(t *testing.T, db *sql.DB, server *httptest.Server, f managedRenameEvidenceFixture, transport http.RoundTripper,
	op operations.Operation, superseded string,
) {
	t.Helper()
	ctx := t.Context()
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	command := "verify-database-rename"
	if op.ResourceKind == provider.CacheInstance {
		command = "verify-cache-rename"
	}
	if !cloudmanager.ValidCommand([]string{command, scope.Tenant, scope.Project, op.ID}) {
		t.Fatal("实例改名采证命令未注册")
	}
	binding, err := identity.NewStore(db).CloudAccountBinding(ctx, scope.Tenant, f.vendor)
	if err != nil {
		t.Fatal(err)
	}
	config := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, AllowDatabaseRename: true, AllowCacheRename: true}
	if f.vendor == provider.HuaweiECS {
		config.ProjectID, config.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
	} else {
		config.AccessKeyID, config.AccessKeySecret, config.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	profile := cloud.PublicCloudProfile{Ref: binding.CredentialRef, CredentialRevision: binding.Revision, Config: config}
	dir := t.TempDir()
	profilePath, manifest := filepath.Join(dir, "profile.json"), filepath.Join(dir, "profiles.json")
	saveWorkloadProfile(t, profilePath, profile)
	saveWorkloadProfile(t, manifest, map[string]string{binding.CredentialRef: profilePath})
	var calls, instanceReads int
	var afterRead func()
	readOnly := tlsEvidenceWire(func(req *http.Request) (*http.Response, error) {
		action, service := "DescribeDBInstances", "rds."
		if op.ResourceKind == provider.CacheInstance {
			action, service = "DescribeInstances", "dcs."
		}
		pointRead := req.Header.Get("X-TC-Action") == action || req.Header.Get("X-ACS-Action") == action ||
			(req.Method == http.MethodGet && strings.HasPrefix(req.Host, service) && strings.HasSuffix(req.URL.Path, "/instances"))
		huaweiTokenRead := req.Method == http.MethodGet && req.URL.Host == "iam.myhuaweicloud.com" && req.URL.Path == "/v3/auth/tokens"
		if !pointRead && !huaweiTokenRead && !bucketEvidenceIdentityRequest(req) {
			t.Errorf("实例改名采证发出了意外的 %s 请求，端点 %s%s", req.Method, req.Host, req.URL.Path)
		}
		calls++
		response, err := transport.RoundTrip(req)
		if pointRead {
			instanceReads++
			if afterRead != nil {
				afterRead()
			}
		}
		return response, err
	})
	run := func(project identity.Scope, token, operation string) (operations.ManagedRenameEvidenceReport, int, error) {
		t.Helper()
		var output bytes.Buffer
		prior := calls
		err := cloud.RunManagedRenameEvidence(ctx, operations.NewStore(db), project, token, operation, manifest, op.ResourceKind, readOnly, &output)
		var report operations.ManagedRenameEvidenceReport
		if output.Len() != 0 && json.Unmarshal(output.Bytes(), &report) != nil {
			t.Fatal("实例改名采证输出不是有效 JSON")
		}
		if strings.Contains(output.String(), f.receipt) || strings.Contains(output.String(), fixtureLaunchSecret) || strings.Contains(output.String(), fixtureHuaweiIAM) {
			t.Fatal("采证输出暴露了明文回执或凭据")
		}
		return report, calls - prior, err
	}
	beforeWrites := f.writes.Load()
	report, _, err := run(scope, f.token, op.ID)
	receipt := ""
	if op.ProviderRequestID != "" {
		hash := sha256.Sum256([]byte(op.ProviderRequestID))
		receipt = hex.EncodeToString(hash[:])
	}
	intent := report.RenameIntent(op.ResourceKind)
	if err != nil || !report.Passed || report.AssetID != f.id || report.Region != f.region || intent == nil || *intent != *op.ManagedRenameIntent() ||
		report.ObservedName != intent.Name || report.ReceiptSHA256 != receipt || !report.Lifecycle.Valid(op.ID) || instanceReads != 1 || f.writes.Load() != beforeWrites {
		t.Fatalf("实例改名采证未绑定实际只读结果，报告=%+v，错误=%v", report, err)
	}
	verifyManagedRenameRelease(t, db, server, f.vendor, f.token, op, report)
	if superseded == "" {
		return
	}
	other := identity.Scope{Tenant: scope.Tenant, Project: "other"}
	for _, test := range []struct {
		project   identity.Scope
		token, id string
	}{{scope, f.token, superseded}, {other, f.token, op.ID}, {scope, f.reviewer, op.ID}} {
		if rejected, requests, err := run(test.project, test.token, test.id); err == nil || requests != 0 || rejected.Version != 0 {
			t.Fatal("过期或越权采证到达了厂商")
		}
	}
	profile.CredentialRevision++
	saveWorkloadProfile(t, profilePath, profile)
	if rejected, requests, err := run(scope, f.token, op.ID); err == nil || requests != 0 || rejected.Version != 0 {
		t.Fatal("错误的凭据代次到达了厂商")
	}
	profile.CredentialRevision--
	saveWorkloadProfile(t, profilePath, profile)
	f.wrongTarget.Store(true)
	rejected, _, err := run(scope, f.token, op.ID)
	f.wrongTarget.Store(false)
	if err == nil || rejected.Passed || rejected.ObservedName != "" {
		t.Fatal("错误的厂商实例被当作有效改名证据")
	}
	afterRead = func() {
		pitrExec(t, db, `UPDATE cmp_memberships SET active=false,revision=revision+1 WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`)
	}
	rejected, _, err = run(scope, f.token, op.ID)
	pitrExec(t, db, `UPDATE cmp_memberships SET active=true,revision=revision+1 WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`)
	if err == nil || rejected.Version != 0 || f.writes.Load() != beforeWrites {
		t.Fatal("采证撤权后仍然发布了报告或执行了远端写入")
	}
}

func verifyManagedRenameRelease(t *testing.T, db *sql.DB, server *httptest.Server, vendor, token string, op operations.Operation, report operations.ManagedRenameEvidenceReport) {
	t.Helper()
	ctx := t.Context()
	var until time.Time
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&until); err != nil {
		t.Fatal(err)
	}
	// Go 测试程序没有候选提交的构建元数据。其余证据来自实际账本与厂商读回。
	report.BuildRevision = managedRenameRevision
	args, draft, key := operationReleaseFixtureWithReviewKey(t, server.URL, vendor, op, op.CreatedAt, until,
		operationReleaseFixtureOptions{ManagedRename: &report})
	var prepared bytes.Buffer
	prepareArgs := append([]string{"prepare-release-evidence"}, args[1:len(args)-2]...)
	if err := commands.RunOperationsClient(ctx, prepareArgs, server.URL, token, bytes.NewReader(draft), &prepared,
		server.Client().Transport); err != nil {
		t.Fatalf("实例改名待签验收失败：%v", err)
	}
	if err := os.WriteFile(args[len(args)-1], ed25519.Sign(key, prepared.Bytes()), 0600); err != nil {
		t.Fatal(err)
	}
	var verified bytes.Buffer
	err := commands.RunOperationsClient(ctx, args, server.URL, token, &prepared, &verified, server.Client().Transport)
	var result struct {
		Passed bool `json:"passed"`
	}
	if json.Unmarshal(verified.Bytes(), &result) != nil || err != nil || !result.Passed {
		t.Fatalf("实例改名签名验收失败，报告=%s，错误=%v", &verified, err)
	}
}
