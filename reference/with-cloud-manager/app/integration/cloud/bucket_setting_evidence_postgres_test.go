package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func checkBucketSettingEvidence(t *testing.T, db *sql.DB, f *bucketFixture, op operations.Operation, profilePath string, transport http.RoundTripper, superseded string) operations.BucketSettingEvidenceReport {
	t.Helper()
	const token = "fixture-bucket-setting-evidence-admin"
	const ref = "fixture/snapshot-delete"
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	ctx := t.Context()
	digest := sha256.Sum256([]byte(token))
	bucketSweepSQL(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','evidence-admin','service','fixture','evidence-admin') ON CONFLICT DO NOTHING;
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
		VALUES ('tenant','project','evidence-admin','admin') ON CONFLICT DO NOTHING`)
	bucketSweepSQL(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','evidence-admin',now()+interval '10 minutes') ON CONFLICT DO NOTHING`, digest[:])
	var profile cloud.PublicCloudProfile
	if err := cloud.LoadPrivateProfile(profilePath, &profile); err != nil {
		t.Fatal(err)
	}
	profile.CredentialRevision = op.BucketSettingEvidenceIntent().CredentialRevision
	dir := t.TempDir()
	profilePath, profilesPath := filepath.Join(dir, "profile.json"), filepath.Join(dir, "profiles.json")
	saveWorkloadProfile(t, profilePath, profile)
	saveWorkloadProfile(t, profilesPath, map[string]string{ref: profilePath})
	var calls int
	var afterResponse func()
	readOnly := tlsEvidenceWire(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet && !bucketEvidenceIdentityRequest(r) {
			t.Errorf("采证发出了意外的 %s 请求，端点 %s%s", r.Method, r.URL.Host, r.URL.Path)
		}
		res, err := transport.RoundTrip(r)
		if afterResponse != nil {
			afterResponse()
		}
		return res, err
	})
	run := func(selected identity.Scope, credential string) (operations.BucketSettingEvidenceReport, int, error) {
		t.Helper()
		var output bytes.Buffer
		start := calls
		writeCredentials := f.writeCredentials.Load()
		err := cloud.RunBucketSettingEvidence(ctx, operations.NewStore(db), selected, credential, op.ID, profilesPath, readOnly, &output)
		if f.writeCredentials.Load() != writeCredentials {
			t.Fatal("采证申请了 OBS 写权限")
		}
		var report operations.BucketSettingEvidenceReport
		if output.Len() > 0 && json.Unmarshal(output.Bytes(), &report) != nil {
			t.Fatal("采证报告不是有效 JSON")
		}
		if strings.Contains(output.String(), token) || strings.Contains(output.String(), fixtureLaunchSecret) ||
			(op.ProviderRequestID != "" && strings.Contains(output.String(), op.ProviderRequestID)) {
			t.Fatal("采证报告暴露了凭据或原始回执")
		}
		return report, calls - start, err
	}
	wantReceipt := ""
	if op.ProviderRequestID != "" {
		hash := sha256.Sum256([]byte(op.ProviderRequestID))
		wantReceipt = hex.EncodeToString(hash[:])
	}
	report, n, err := run(scope, token)
	if err != nil || n < 3 || !report.Passed || report.Action != op.Action || report.AssetID != op.AssetID ||
		report.Intent != op.BucketSettingEvidenceIntent() || report.ObservedState != report.Intent.Target ||
		report.ProviderAPIVersion != operations.BucketSettingEvidenceProtocol(f.vendor) || report.ReceiptSHA256 != wantReceipt || !report.Lifecycle.Valid(op.ID) {
		t.Fatalf("厂商只读回查未生成匹配的证据，读取=%d，报告=%+v，错误=%v", n, report, err)
	}
	if superseded == "" {
		return report
	}
	var old bytes.Buffer
	before := calls
	if err := cloud.RunBucketSettingEvidence(ctx, operations.NewStore(db), scope, token, superseded, profilesPath, readOnly, &old); err == nil || old.Len() != 0 || calls != before {
		t.Fatal("已被后续变更覆盖的操作调用了厂商采证")
	}
	if rejected, n, err := run(scope, bucketVersionActor); err == nil || n != 0 || rejected.Version != 0 {
		t.Fatal("无管理权的操作人调用了厂商采证")
	}
	other := identity.Scope{Tenant: scope.Tenant, Project: "other"}
	if rejected, n, err := run(other, token); err == nil || n != 0 || rejected.Version != 0 {
		t.Fatal("跨项目调用到达厂商端点")
	}
	f.recreated.Store(true)
	rejected, _, err := run(scope, token)
	f.recreated.Store(false)
	if err == nil || rejected.Passed || rejected.ObservedState != "" {
		t.Fatal("同名重建桶被接受为原桶证据")
	}
	afterResponse = func() {
		bucketSweepSQL(t, db, `UPDATE cmp_memberships SET active=false,revision=revision+1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','evidence-admin')`)
	}
	if rejected, n, err := run(scope, token); err == nil || n != 1 || rejected.Version != 0 {
		t.Fatal("采证撤权后继续访问厂商或发布报告")
	}
	return report
}

func bucketEvidenceIdentityRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	switch r.URL.Host {
	case "sts.tencentcloudapi.com":
		return r.Header.Get("X-TC-Action") == "GetCallerIdentity"
	case "sts.aliyuncs.com":
		return r.Header.Get("X-ACS-Action") == "GetCallerIdentity"
	case "iam.myhuaweicloud.com":
		return r.URL.Path == "/v3.0/OS-CREDENTIAL/securitytokens"
	default:
		return false
	}
}
