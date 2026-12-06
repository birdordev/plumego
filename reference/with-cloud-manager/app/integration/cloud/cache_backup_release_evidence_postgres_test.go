package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func checkCacheBackupReleaseEvidence(t *testing.T, db *sql.DB, server *httptest.Server, fixture *cacheRenameFixture,
	transport http.RoundTripper, op operations.Operation, writes func() int32,
) {
	t.Helper()
	ctx := t.Context()
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	if !cloudmanager.ValidCommand([]string{"verify-cache-backup", scope.Tenant, scope.Project, op.ID}) {
		t.Fatal("未注册缓存备份采证命令")
	}
	pitrExec(t, db, `UPDATE cmp_memberships SET role='admin',revision=revision+1
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator') AND role='operator'`)
	binding, err := identity.NewStore(db).CloudAccountBinding(ctx, scope.Tenant, fixture.vendor)
	if err != nil {
		t.Fatal(err)
	}
	config := publiccloud.Config{AccountID: fixture.account, Regions: []string{fixture.region}, AllowCacheBackup: true}
	if fixture.vendor == provider.HuaweiECS {
		config.ProjectID, config.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
	} else {
		config.AccessKeyID, config.AccessKeySecret, config.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	profile := cloud.PublicCloudProfile{Ref: binding.CredentialRef, CredentialRevision: binding.Revision, Config: config}
	dir := t.TempDir()
	profilePath, manifest := filepath.Join(dir, "profile.json"), filepath.Join(dir, "profiles.json")
	saveWorkloadProfile(t, profilePath, profile)
	saveWorkloadProfile(t, manifest, map[string]string{binding.CredentialRef: profilePath})
	var calls, reads int
	var replaceFile bool
	var afterRead func()
	readOnly := tlsEvidenceWire(func(req *http.Request) (*http.Response, error) {
		read := cacheBackupEvidenceRead(req)
		huaweiTokenRead := req.Method == http.MethodGet && req.URL.Host == "iam.myhuaweicloud.com" && req.URL.Path == "/v3/auth/tokens"
		if !read && !huaweiTokenRead && !bucketEvidenceIdentityRequest(req) {
			t.Errorf("缓存备份采证发送了未批准的 %s 请求，端点 %s%s", req.Method, req.Host, req.URL.Path)
		}
		calls++
		response, err := transport.RoundTrip(req)
		if replaceFile && err == nil && req.Header.Get("X-ACS-Action") == "DescribeBackups" {
			raw, readErr := io.ReadAll(response.Body)
			if closeErr := response.Body.Close(); closeErr != nil {
				t.Error(closeErr)
			}
			if readErr != nil {
				return nil, readErr
			}
			old := []byte(`"BackupId":` + op.CacheBackupIntent.BackupFileIDs[0])
			updated := bytes.Replace(raw, old, []byte(`"BackupId":9007199254780000`), 1)
			response.Body = io.NopCloser(bytes.NewReader(updated))
			response.ContentLength = int64(len(updated))
		}
		if read {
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
		err := cloud.RunCacheBackupEvidence(ctx, operations.NewStore(db), project, token, op.ID, manifest, readOnly, &output)
		var report operations.ManagedBackupEvidenceReport
		if output.Len() != 0 && json.Unmarshal(output.Bytes(), &report) != nil {
			t.Fatal("缓存备份采证未返回有效 JSON")
		}
		private := []string{op.ProviderRequestID, op.CacheBackupIntent.BackupID, fixtureLaunchSecret, fixtureHuaweiIAM}
		private = append(private, op.CacheBackupIntent.ProviderJobIDs...)
		private = append(private, op.CacheBackupIntent.BackupFileIDs...)
		for _, value := range private {
			if value != "" && strings.Contains(output.String(), `"`+value+`"`) {
				t.Fatal("缓存备份报告暴露了原始备份标识、回执或凭据")
			}
		}
		return report, calls - before, err
	}
	beforeWrites := writes()
	report, _, err := run(scope, cacheRenameActor)
	if err != nil || !report.Passed || report.AssetID != op.AssetID || report.Account != op.Account || report.CacheBackup == nil ||
		*report.CacheBackup != op.CacheBackupIntent.CacheBackupEvidenceIntent ||
		report.BackupFingerprint != op.CacheBackupIntent.EvidenceFingerprint(op.ProviderRequestID) ||
		!report.Lifecycle.Valid(op.ID) || reads == 0 || writes() != beforeWrites {
		t.Fatalf("缓存备份采证未绑定厂商只读结果：%+v %v", report, err)
	}
	verifyManagedBackupEvidenceRelease(t, db, server, fixture.vendor, cacheRenameActor, op, report)
	if op.CacheBackupIntent.ProviderVariant == "Machine/cluster" && len(op.CacheBackupIntent.ProviderJobIDs) == 2 {
		replaceFile = true
		rejected, _, err := run(scope, cacheRenameActor)
		if err == nil || rejected.Version == 0 || rejected.Passed || rejected.BackupFingerprint != "" || writes() != beforeWrites {
			t.Fatal("同一任务下更换备份文件后仍签发了证据或执行了写入")
		}
	}
	if fixture.vendor != provider.HuaweiECS || op.ProviderRequestID != "" {
		return
	}
	for _, invalid := range []struct {
		scope identity.Scope
		token string
	}{{identity.Scope{Tenant: scope.Tenant, Project: "other"}, cacheRenameActor}, {scope, cacheRenameReviewer}} {
		if report, requests, err := run(invalid.scope, invalid.token); err == nil || requests != 0 || report.Version != 0 {
			t.Fatal("越权的缓存备份采证到达了厂商")
		}
	}
	profile.CredentialRevision++
	saveWorkloadProfile(t, profilePath, profile)
	if report, requests, err := run(scope, cacheRenameActor); err == nil || requests != 0 || report.Version != 0 {
		t.Fatal("过期凭据代次的缓存备份采证到达了厂商")
	}
	profile.CredentialRevision--
	saveWorkloadProfile(t, profilePath, profile)
	afterRead = func() {
		pitrExec(t, db, `UPDATE cmp_memberships SET active=false,revision=revision+1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`)
	}
	rejected, _, err := run(scope, cacheRenameActor)
	pitrExec(t, db, `UPDATE cmp_memberships SET active=true,revision=revision+1
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`)
	if err == nil || rejected.Version != 0 || writes() != beforeWrites {
		t.Fatal("采证期间撤权后仍发布了备份证据或发送了写入")
	}
}

func cacheBackupEvidenceRead(req *http.Request) bool {
	if req.Method == http.MethodGet && strings.HasPrefix(req.Host, "dcs.") && strings.Contains(req.URL.Path, "/instances") {
		return true
	}
	switch req.Header.Get("X-TC-Action") {
	case "DescribeInstances", "DescribeTaskInfo", "DescribeInstanceBackups":
		return true
	}
	switch req.Header.Get("X-ACS-Action") {
	case "DescribeInstances", "DescribeBackups", "DescribeClusterBackupList":
		return true
	}
	return false
}
