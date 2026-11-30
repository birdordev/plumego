package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestProjectCloudPreflightChecksBindingBeforeAndAfterScan(t *testing.T) {
	db := dbtest.Open(t)
	ctx := t.Context()
	for _, migrate := range []func(context.Context, *sql.DB) error{
		identity.Migrate, inventory.Migrate, identity.MigrateServiceTokens, controller.Migrate, identity.MigrateAccounts, operations.Migrate,
	} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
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
	store := operations.NewStore(db)
	var frozen operations.RecoveryFence
	for _, tc := range []struct {
		name, tenant, project, ref, issue string
		calls                             int
	}{
		{"shared-viewer", "lab", "shared", "private-tc", "", 2},
		{"missing-share", "lab", "denied", "private-tc", "account_binding_unverified", 0},
		{"another-tenant", "other", "shared", "private-tc", "account_binding_unverified", 0},
		{"wrong-reference", "lab", "shared", "private-wrong", "account_binding_unverified", 0},
		{"freeze-during-discovery", "lab", "shared", "private-tc", "recovery_binding_changed", 2},
		{"read-only-during-freeze", "lab", "shared", "private-tc", "", 2},
		{"thaw-during-discovery", "lab", "shared", "private-tc", "recovery_binding_changed", 2},
		{"after-thaw", "lab", "shared", "private-tc", "", 2},
		{"rotated-after-discovery", "lab", "shared", "private-tc", "account_binding_changed", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := identity.Scope{Tenant: tc.tenant, Project: tc.project}
			candidate := entry
			candidate.CredentialRef = tc.ref
			body := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: []cloudPreflightCase{candidate}})
			calls := 0
			var vendorReadAt time.Time
			vendor := preflightFixtureTransport(t, "", &calls)
			transport := preflightRoundTrip(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("X-TC-Action") == "DescribeInstances" {
					if err := db.QueryRowContext(req.Context(), "SELECT clock_timestamp()").Scan(&vendorReadAt); err != nil {
						t.Fatal(err)
					}
					var err error
					switch tc.name {
					case "freeze-during-discovery":
						frozen, err = store.FreezeRecoveryDispatch(req.Context(), "preflight-test/freeze")
					case "thaw-during-discovery":
						if frozen.CutoffAt == nil {
							t.Fatal("missing recovery freeze")
						}
						proof := operations.RecoveryProof{Version: 1, Generation: frozen.Generation, FreezeEvidence: frozen.FreezeEvidence,
							Evidence: "preflight-test/thaw", CutoffAt: *frozen.CutoffAt, CoverageFrom: frozen.CutoffAt.Add(-time.Minute),
							ExpectedOperations: []operations.RecoveryAdmission{}}
						_, err = store.ThawRecoveryDispatch(req.Context(), proof, sha256.Sum256([]byte("fixture/thaw-proof")))
					case "rotated-after-discovery":
						_, err = db.ExecContext(req.Context(), `UPDATE cmp_cloud_accounts SET credential_ref='private-new',mode='pending'
							WHERE tenant_id='lab' AND account_id='account-a'`)
					}
					if err != nil {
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
			if passed {
				recovery := report.Binding.Recovery
				if recovery == nil || report.StartedAt.After(vendorReadAt) || report.FinishedAt.Before(vendorReadAt) {
					t.Fatalf("missing database snapshot covering discovery: %+v", report)
				}
				switch tc.name {
				case "shared-viewer":
					if recovery.Generation != 0 || recovery.Frozen || !recovery.ThawedAt.IsZero() {
						t.Fatalf("unexpected initial recovery binding: %+v", recovery)
					}
				case "read-only-during-freeze":
					if recovery.Generation != frozen.Generation || !recovery.Frozen || !recovery.ThawedAt.IsZero() {
						t.Fatalf("incorrect frozen binding: %+v", recovery)
					}
				case "after-thaw":
					var thawedAt time.Time
					if err := db.QueryRowContext(ctx, `SELECT recorded_at FROM cmp_operation_recovery_fence_events
						WHERE generation=$1 AND action='thaw'`, frozen.Generation).Scan(&thawedAt); err != nil {
						t.Fatal(err)
					}
					if recovery.Generation != frozen.Generation || recovery.Frozen || !recovery.ThawedAt.Equal(thawedAt) ||
						!report.StartedAt.After(thawedAt) {
						t.Fatalf("incorrect thawed recovery binding: %+v", recovery)
					}
				}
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
