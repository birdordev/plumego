package cloudtest

import (
	"bytes"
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
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func checkDatabaseRecoveryEvidence(t *testing.T, db *sql.DB, config publiccloud.Config, transport http.RoundTripper,
	op operations.Operation, writes func() int32,
) {
	t.Helper()
	ctx := t.Context()
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	if !cloudmanager.ValidCommand([]string{"verify-database-recovery", scope.Tenant, scope.Project, op.ID}) {
		t.Fatal("未注册数据库恢复采证命令")
	}
	pitrExec(t, db, `UPDATE cmp_memberships SET role='admin',revision=revision+1
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator') AND role='operator'`)
	binding, err := identity.NewStore(db).CloudAccountBinding(ctx, scope.Tenant, op.Account)
	if err != nil {
		t.Fatal(err)
	}
	profile := cloud.PublicCloudProfile{Ref: binding.CredentialRef, CredentialRevision: binding.Revision, Config: config}
	dir := t.TempDir()
	profilePath, manifest := filepath.Join(dir, "profile.json"), filepath.Join(dir, "profiles.json")
	saveWorkloadProfile(t, profilePath, profile)
	saveWorkloadProfile(t, manifest, map[string]string{binding.CredentialRef: profilePath})
	var calls, databaseReads int
	var afterRead func()
	readOnly := tlsEvidenceWire(func(req *http.Request) (*http.Response, error) {
		calls++
		databaseRead := strings.HasPrefix(req.Header.Get("X-TC-Action"), "Describe") ||
			strings.HasPrefix(req.Header.Get("X-ACS-Action"), "Describe") || (req.Method == http.MethodGet && strings.HasPrefix(req.Host, "rds."))
		iamRead := req.Method == http.MethodGet && req.URL.Host == "iam.myhuaweicloud.com" && req.URL.Path == "/v3/auth/tokens"
		if !databaseRead && !iamRead && !bucketEvidenceIdentityRequest(req) {
			t.Errorf("恢复采证发送了未批准的请求 %s %s%s", req.Method, req.Host, req.URL.Path)
		}
		response, err := transport.RoundTrip(req)
		if databaseRead {
			databaseReads++
			if afterRead != nil {
				afterRead()
				afterRead = nil
			}
		}
		return response, err
	})
	run := func(project identity.Scope, token string) (operations.DatabaseRecoveryEvidenceReport, int, error) {
		t.Helper()
		before := calls
		var output bytes.Buffer
		err := cloud.RunDatabaseRecoveryEvidence(ctx, operations.NewStore(db), project, token, op.ID, manifest, readOnly, &output)
		var report operations.DatabaseRecoveryEvidenceReport
		if output.Len() != 0 && json.Unmarshal(output.Bytes(), &report) != nil {
			t.Fatal("恢复采证输出无效")
		}
		for _, private := range []string{op.ProviderRequestID, op.DatabaseRecoveryIntent.BackupID, op.DatabaseRecoveryIntent.BackupFileID,
			fixtureLaunchSecret, fixtureHuaweiIAM} {
			if private != "" && strings.Contains(output.String(), `"`+private+`"`) {
				t.Fatal("恢复报告包含原始回执、备份或凭据")
			}
		}
		return report, calls - before, err
	}
	writesBefore := writes()
	report, _, err := run(scope, recoveryActor)
	if err != nil || !report.Passed || report.Intent.TargetID != op.DatabaseRecoveryIntent.TargetID ||
		report.Intent.TargetRegion != op.DatabaseRecoveryIntent.TargetRegion(op.Region) || report.Account != op.Account ||
		report.ReadbackFingerprint != report.Intent.ReadbackFingerprint(op.ProviderRequestID) || !report.Lifecycle.Valid(op.ID) || databaseReads == 0 || writes() != writesBefore {
		t.Fatalf("恢复采证未绑定厂商只读结果 %+v %v", report, err)
	}
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	server := managedBackupEvidenceAPI(t, api)
	report.BuildRevision = managedBackupEvidenceRevision
	fixture := captureDatabaseRecoveryFixtureData(t, db, op, report)
	var until time.Time
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&until); err != nil {
		t.Fatal(err)
	}
	verifyCollectedOperationRelease(t, server, binding.Provider, recoveryActor, op, until, operationReleaseFixtureOptions{DatabaseRecovery: &fixture})
	if binding.Provider != provider.HuaweiECS || report.Intent.Engine != "mysql" {
		return
	}
	for _, invalid := range []struct {
		scope identity.Scope
		token string
	}{{identity.Scope{Tenant: scope.Tenant, Project: "other"}, recoveryActor}, {scope, recoveryReviewer}} {
		if report, requests, err := run(invalid.scope, invalid.token); err == nil || requests != 0 || report.Version != 0 {
			t.Fatal("越权的恢复采证到达了厂商")
		}
	}
	profile.CredentialRevision++
	saveWorkloadProfile(t, profilePath, profile)
	if report, requests, err := run(scope, recoveryActor); err == nil || requests != 0 || report.Version != 0 {
		t.Fatal("过期凭据代次的恢复采证到达了厂商")
	}
	profile.CredentialRevision--
	saveWorkloadProfile(t, profilePath, profile)
	const target = `FROM cmp_database_recovery_intents AS i WHERE i.operation_id=$1
		AND (o.scope_id,o.external_id)=(i.registered_scope_id,i.provider_resource_id)`
	var originalLinks []byte
	if err := db.QueryRowContext(ctx, `SELECT o.links FROM cmp_inventory_objects AS o JOIN cmp_database_recovery_intents AS i
		ON (o.scope_id,o.external_id)=(i.registered_scope_id,i.provider_resource_id) WHERE i.operation_id=$1`, op.ID).Scan(&originalLinks); err != nil {
		t.Fatal(err)
	}
	pitrExec(t, db, `UPDATE cmp_inventory_objects AS o SET links='[]' `+target, op.ID)
	if report, requests, err := run(scope, recoveryActor); err == nil || requests != 0 || report.Version != 0 {
		t.Fatal("库存中的目标 VPC 失效后仍开始采证")
	}
	pitrExec(t, db, `UPDATE cmp_inventory_objects AS o SET links=$2::jsonb `+target, op.ID, originalLinks)
	afterRead = func() {
		pitrExec(t, db, `UPDATE cmp_memberships SET active=false,revision=revision+1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`)
	}
	if report, _, err := run(scope, recoveryActor); err == nil || report.Version != 0 || writes() != writesBefore {
		t.Fatal("采证期间撤权后仍发布了证据或发送了写入")
	}
}
