package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func TestProjectCloudPreflightChecksBindingBeforeAndAfterScan(t *testing.T) {
	db := dbtest.Open(t)
	ctx := t.Context()
	if err := identity.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := identity.MigrateServiceTokens(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_tenants VALUES ('lab'),('other');
		INSERT INTO cmp_projects VALUES ('lab','owner'),('lab','shared'),('lab','denied'),('other','shared');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('lab','reader','service','test','reader');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
			('lab','shared','reader','viewer'),('lab','denied','reader','viewer');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode,credential_revision) VALUES
			('lab','account-a','owner','tencent-cvm','100000000001','private-tc','read_only',41),
			('other','account-a','shared','tencent-cvm','100000000003','private-third','read_only',82);
		INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','account-a','shared');`); err != nil {
		t.Fatal(err)
	}
	const token = "private-project-preflight-fixture-token"
	digest := sha256.Sum256([]byte(token))
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','reader',statement_timestamp()+interval '5 minutes')`, digest[:]); err != nil {
		t.Fatal(err)
	}
	minimum := 1
	entry := cloudPreflightCase{Name: "instance", Account: "account-a", Provider: provider.TencentCVM, CredentialRef: "private-tc",
		ExpectedIdentity: "100000000001", Region: "ap-guangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2}
	getenv := preflightControllerProfiles(t, map[string]string{"private-tc": preflightFixtureProfiles(t)("CLOUD_MANAGER_TENCENT_PROFILE")})
	for _, tc := range []struct {
		name, tenant, project, ref, issue string
		calls                             int
	}{
		{"shared-viewer", "lab", "shared", "private-tc", "", 2},
		{"missing-share", "lab", "denied", "private-tc", "account_binding_unverified", 0},
		{"another-tenant", "other", "shared", "private-tc", "account_binding_unverified", 0},
		{"wrong-reference", "lab", "shared", "private-wrong", "account_binding_unverified", 0},
		{"rotated-after-discovery", "lab", "shared", "private-tc", "account_binding_changed", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := identity.Scope{Tenant: tc.tenant, Project: tc.project}
			candidate := entry
			candidate.CredentialRef = tc.ref
			body := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: []cloudPreflightCase{candidate}})
			calls := 0
			vendor := preflightFixtureTransport(t, "", &calls)
			transport := preflightRoundTrip(func(req *http.Request) (*http.Response, error) {
				if tc.issue == "account_binding_changed" && req.Header.Get("X-TC-Action") == "DescribeInstances" {
					if _, err := db.ExecContext(req.Context(), `UPDATE cmp_cloud_accounts SET credential_ref='private-new',mode='pending'
						WHERE tenant_id='lab' AND account_id='account-a'`); err != nil {
						t.Fatal(err)
					}
				}
				return vendor.RoundTrip(req)
			})
			var output bytes.Buffer
			err := RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), scope, token, getenv, bytes.NewReader(body), &output, transport)
			var report cloudPreflightReport
			if json.Unmarshal(output.Bytes(), &report) != nil {
				t.Fatalf("no report: %v", err)
			}
			passed := tc.issue == ""
			if (err == nil) != passed || report.Passed != passed || report.BindingIssue != tc.issue || calls != tc.calls {
				t.Fatalf("report = %+v, requests = %d, error = %v", report, calls, err)
			}
			if passed && (report.Binding == nil || report.Binding.Tenant != tc.tenant || report.Binding.Project != tc.project || report.Binding.Revisions[entry.Account] != 41) {
				t.Fatalf("missing project binding: %+v", report.Binding)
			}
			if !passed && report.Binding != nil {
				t.Fatalf("failed run supplied a verified binding: %+v", report.Binding)
			}
			if strings.Contains(output.String(), "private-") || strings.Contains(output.String(), candidate.ExpectedIdentity) {
				t.Fatal("report leaked a private binding")
			}
		})
	}
}
