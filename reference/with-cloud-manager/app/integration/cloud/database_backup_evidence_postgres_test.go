package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

const managedBackupEvidenceRevision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func managedBackupEvidenceAPI(t *testing.T, api http.Handler) *httptest.Server {
	t.Helper()
	local := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, managedBackupEvidenceRevision)
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(local.Close)
	return local
}

func checkDatabaseBackupEvidence(t *testing.T, db *sql.DB, server *httptest.Server, f *vpcCreationFixture,
	transport http.RoundTripper, op operations.Operation, writes func() int32,
) {
	t.Helper()
	ctx := t.Context()
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	if !cloudmanager.ValidCommand([]string{"verify-database-backup", scope.Tenant, scope.Project, op.ID}) {
		t.Fatal("未注册数据库备份采证命令")
	}
	pitrExec(t, db, `UPDATE cmp_memberships SET role='admin',revision=revision+1
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator') AND role='operator'`)
	binding, err := identity.NewStore(db).CloudAccountBinding(ctx, scope.Tenant, f.vendor)
	if err != nil {
		t.Fatal(err)
	}
	config := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, AllowDatabaseBackup: true}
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
	var reads, calls int
	var afterRead func()
	readOnly := tlsEvidenceWire(func(req *http.Request) (*http.Response, error) {
		pointRead := allowedDatabaseBackupEvidenceRead(req)
		huaweiTokenRead := req.Method == http.MethodGet && req.URL.Host == "iam.myhuaweicloud.com" && req.URL.Path == "/v3/auth/tokens"
		if !pointRead && !huaweiTokenRead && !bucketEvidenceIdentityRequest(req) {
			t.Errorf("数据库备份采证发送了未批准的 %s 请求，端点 %s%s", req.Method, req.Host, req.URL.Path)
		}
		calls++
		response, err := transport.RoundTrip(req)
		if pointRead {
			reads++
			if afterRead != nil {
				afterRead()
			}
		}
		return response, err
	})
	run := func(project identity.Scope, token string) (operations.ManagedBackupEvidenceReport, int, error) {
		t.Helper()
		before := calls
		var output bytes.Buffer
		err := cloud.RunDatabaseBackupEvidence(ctx, operations.NewStore(db), project, token, op.ID, manifest, readOnly, &output)
		var report operations.ManagedBackupEvidenceReport
		if output.Len() != 0 && json.Unmarshal(output.Bytes(), &report) != nil {
			t.Fatal("数据库备份采证未返回有效 JSON")
		}
		for _, private := range []string{op.ProviderRequestID, op.DatabaseBackupIntent.BackupID, op.DatabaseBackupIntent.Name,
			op.DatabaseBackupIntent.ProviderJobID, fixtureLaunchSecret, fixtureHuaweiIAM} {
			if private != "" && strings.Contains(output.String(), `"`+private+`"`) {
				t.Fatal("数据库备份报告暴露了原始备份标识、回执或凭据")
			}
		}
		return report, calls - before, err
	}
	beforeWrites := writes()
	report, _, err := run(scope, recoveryActor)
	if err != nil || !report.Passed || report.AssetID != op.AssetID || report.Account != op.Account ||
		(report.DatabaseBackup == nil || *report.DatabaseBackup != op.DatabaseBackupIntent.DatabaseBackupEvidenceIntent) ||
		report.BackupFingerprint != op.DatabaseBackupIntent.EvidenceFingerprint(op.ProviderRequestID) ||
		!report.Lifecycle.Valid(op.ID) || reads == 0 || writes() != beforeWrites {
		t.Fatalf("数据库备份采证未绑定厂商只读结果：%+v %v", report, err)
	}
	verifyManagedBackupEvidenceRelease(t, db, server, f.vendor, recoveryActor, op, report)
	if f.vendor != provider.HuaweiECS || op.DatabaseBackupIntent.Engine != "mysql" || op.ProviderRequestID != "" {
		return
	}
	for _, invalid := range []struct {
		scope identity.Scope
		token string
	}{{identity.Scope{Tenant: scope.Tenant, Project: "other"}, recoveryActor}, {scope, recoveryReviewer}} {
		if report, requests, err := run(invalid.scope, invalid.token); err == nil || requests != 0 || report.Version != 0 {
			t.Fatal("越权的数据库备份采证到达了厂商")
		}
	}
	profile.CredentialRevision++
	saveWorkloadProfile(t, profilePath, profile)
	if report, requests, err := run(scope, recoveryActor); err == nil || requests != 0 || report.Version != 0 {
		t.Fatal("过期凭据代次的数据库备份采证到达了厂商")
	}
	profile.CredentialRevision--
	saveWorkloadProfile(t, profilePath, profile)
	afterRead = func() {
		pitrExec(t, db, `UPDATE cmp_memberships SET active=false,revision=revision+1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`)
	}
	rejected, _, err := run(scope, recoveryActor)
	pitrExec(t, db, `UPDATE cmp_memberships SET active=true,revision=revision+1
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`)
	if err == nil || rejected.Version != 0 || writes() != beforeWrites {
		t.Fatal("采证期间撤权后仍发布了备份证据或发送了写入")
	}
}

func allowedDatabaseBackupEvidenceRead(req *http.Request) bool {
	if req.Method == http.MethodGet && strings.HasPrefix(req.Host, "rds.") && strings.HasSuffix(req.URL.Path, "/backups") {
		return true
	}
	switch req.Header.Get("X-TC-Action") {
	case "DescribeBackups", "DescribeBaseBackups", "DescribeBackupByFlowId":
		return true
	}
	switch req.Header.Get("X-ACS-Action") {
	case "DescribeBackupTasks", "DescribeBackups":
		return true
	}
	return false
}

func verifyManagedBackupEvidenceRelease(t *testing.T, db *sql.DB, server *httptest.Server, vendor, token string, op operations.Operation,
	report operations.ManagedBackupEvidenceReport,
) {
	t.Helper()
	ctx := t.Context()
	var until time.Time
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&until); err != nil {
		t.Fatal(err)
	}
	// 测试程序没有候选构建元数据。其余证据来自真实账本与厂商夹具。
	report.BuildRevision = managedBackupEvidenceRevision
	options := operationReleaseFixtureOptions{DatabaseBackup: &report}
	if op.ResourceKind == provider.CacheInstance {
		options = operationReleaseFixtureOptions{CacheBackup: &report}
	}
	args, draft, key := operationReleaseFixtureWithReviewKey(t, server.URL, vendor, op, op.CreatedAt, until, options)
	var prepared bytes.Buffer
	prepareArgs := append([]string{"prepare-release-evidence"}, args[1:len(args)-2]...)
	if err := commands.RunOperationsClient(ctx, prepareArgs, server.URL, token, bytes.NewReader(draft), &prepared,
		server.Client().Transport); err != nil {
		t.Fatalf("托管备份待签验收失败：%v", err)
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
		t.Fatalf("托管备份签名验收失败：%s %v", &verified, err)
	}
}
