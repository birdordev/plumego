package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider/publiccloud"
)

func checkCacheRecoveryEvidence(t *testing.T, db *sql.DB, config publiccloud.Config, transport http.RoundTripper,
	op operations.Operation, writes func() int32, nativeDrift func(bool),
) {
	t.Helper()
	const token = "fixture-cache-recovery-evidence-admin"
	ctx := t.Context()
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	if !cloudmanager.ValidCommand([]string{"verify-cache-recovery", scope.Tenant, scope.Project, op.ID}) {
		t.Fatal("未注册缓存恢复采证命令")
	}
	pitrExec(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','cache-evidence','service','fixture','cache-evidence') ON CONFLICT DO NOTHING;
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('tenant','project','cache-evidence','admin') ON CONFLICT DO NOTHING;`)
	digest := sha256.Sum256([]byte(token))
	pitrExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','cache-evidence',now()+interval '10 minutes') ON CONFLICT DO NOTHING`, digest[:])
	binding, err := identity.NewStore(db).CloudAccountBinding(ctx, scope.Tenant, op.Account)
	if err != nil {
		t.Fatal(err)
	}
	profile := cloud.PublicCloudProfile{Ref: binding.CredentialRef, CredentialRevision: binding.Revision, Config: config}
	dir := t.TempDir()
	profilePath, manifest := filepath.Join(dir, "profile.json"), filepath.Join(dir, "profiles.json")
	saveWorkloadProfile(t, profilePath, profile)
	saveWorkloadProfile(t, manifest, map[string]string{binding.CredentialRef: profilePath})
	var calls, cacheReads int
	var afterRead func()
	readOnly := tlsEvidenceWire(func(req *http.Request) (*http.Response, error) {
		calls++
		cacheRead := strings.HasPrefix(req.Header.Get("X-TC-Action"), "Describe") ||
			strings.HasPrefix(req.Header.Get("X-ACS-Action"), "Describe") || (req.Method == http.MethodGet && strings.HasPrefix(req.Host, "dcs."))
		iamRead := req.Method == http.MethodGet && req.URL.Host == "iam.myhuaweicloud.com" && req.URL.Path == "/v3/auth/tokens"
		if !cacheRead && !iamRead && !bucketEvidenceIdentityRequest(req) {
			t.Errorf("缓存采证发送了未批准的请求 %s %s%s", req.Method, req.Host, req.URL.Path)
		}
		response, err := transport.RoundTrip(req)
		if cacheRead {
			cacheReads++
			if afterRead != nil {
				afterRead()
				afterRead = nil
			}
		}
		return response, err
	})
	run := func(project identity.Scope, credential string) (operations.CacheRecoveryEvidenceReport, int, error) {
		t.Helper()
		before := calls
		var output bytes.Buffer
		err := cloud.RunCacheRecoveryEvidence(ctx, operations.NewStore(db), project, credential, op.ID, manifest, readOnly, &output)
		var report operations.CacheRecoveryEvidenceReport
		if output.Len() != 0 && json.Unmarshal(output.Bytes(), &report) != nil {
			t.Fatal("缓存采证输出无效")
		}
		for _, private := range []string{op.ProviderRequestID, op.CacheRecoveryIntent.BackupID, op.CacheRecoveryIntent.BackupOperationID,
			fixtureLaunchSecret, fixtureHuaweiIAM, huaweiRestorePassword, fixtureCacheClonePassword} {
			if private != "" && strings.Contains(output.String(), `"`+private+`"`) {
				t.Fatal("缓存恢复报告包含原始回执、备份或凭据")
			}
		}
		return report, calls - before, err
	}
	writesBefore := writes()
	report, _, err := run(scope, token)
	if err != nil || !report.Passed || report.Intent.TargetID != op.CacheRecoveryIntent.TargetID ||
		report.Intent.ClassicBackupSHA256 != op.CacheRecoveryIntent.ClassicBackupSHA256 ||
		report.ReadbackFingerprint != report.Intent.ReadbackFingerprint(op.ProviderRequestID) || !report.Lifecycle.Valid(op.ID) || cacheReads == 0 || writes() != writesBefore {
		t.Fatalf("缓存恢复采证未绑定厂商只读结果 %+v %v", report, err)
	}
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	server := managedBackupEvidenceAPI(t, api)
	report.BuildRevision = managedBackupEvidenceRevision
	fixture := captureCacheRecoveryFixtureData(t, report)
	var until time.Time
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&until); err != nil {
		t.Fatal(err)
	}
	verifyCollectedOperationRelease(t, server, binding.Provider, token, op, until, operationReleaseFixtureOptions{CacheRecovery: &fixture})
	if op.CacheRecoveryIntent.ClassicBackupSHA256 != "" {
		pitrExec(t, db, `UPDATE cmp_cache_recovery_intents SET classic_backup_digest=decode(repeat('bf',32),'hex') WHERE operation_id=$1`, op.ID)
		if failed, requests, err := run(scope, token); err == nil || requests != 0 || failed.Version != 0 {
			t.Fatal("分片摘要变化后仍到达厂商采证")
		}
		pitrExec(t, db, `UPDATE cmp_cache_recovery_intents SET classic_backup_digest=decode($2,'hex') WHERE operation_id=$1`,
			op.ID, op.CacheRecoveryIntent.ClassicBackupSHA256)
	}
	if nativeDrift == nil {
		return
	}
	nativeDrift(true)
	failed, _, err := run(scope, token)
	nativeDrift(false)
	if err == nil || failed.Passed || failed.Failure == "" || writes() != writesBefore {
		t.Fatal("接受了厂商读回中的隔离漂移")
	}
	if failed, requests, err := run(identity.Scope{Tenant: scope.Tenant, Project: "other"}, token); err == nil || requests != 0 || failed.Version != 0 {
		t.Fatal("越权的缓存恢复采证到达了厂商")
	}
	profile.CredentialRevision++
	saveWorkloadProfile(t, profilePath, profile)
	if failed, requests, err := run(scope, token); err == nil || requests != 0 || failed.Version != 0 {
		t.Fatal("过期凭据代次的缓存恢复采证到达了厂商")
	}
	profile.CredentialRevision--
	saveWorkloadProfile(t, profilePath, profile)
	afterRead = func() {
		pitrExec(t, db, `UPDATE cmp_memberships SET active=false,revision=revision+1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','cache-evidence')`)
	}
	if failed, _, err := run(scope, token); err == nil || failed.Version != 0 || writes() != writesBefore {
		t.Fatal("采证期间撤权后仍发布了缓存恢复证据或发送了写入")
	}
}
