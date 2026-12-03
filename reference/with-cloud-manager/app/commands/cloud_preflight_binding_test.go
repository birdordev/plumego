package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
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
			('lab','account-b','owner','tencent-cvm','100000000005','private-tc-alternate','read_only',12),
			('other','account-a','shared','tencent-cvm','100000000003','private-third','read_only',82);
		INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','account-a','shared'),('lab','account-b','shared');`); err != nil {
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
	primaryPath := versionedPreflightFixtureProfile(t, preflightFixtureProfiles(t)("CLOUD_MANAGER_TENCENT_PROFILE"), 41)
	getenv := preflightControllerProfiles(t, map[string]string{"private-tc": primaryPath})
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
	testProjectPreflightCredentialBinding(t, db, token, entry)
	t.Run("hybrid accounts", func(t *testing.T) { testProjectPreflightHybridBinding(t, db, token) })
	t.Run("private sites", func(t *testing.T) { testProjectPreflightSiteBinding(t, db, token) })
}

func testProjectPreflightCredentialBinding(t *testing.T, db *sql.DB, token string, entry cloudPreflightCase) {
	t.Helper()
	// 前一组用例已换绑主账号，重新建立本组批准的基线。
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_cloud_accounts SET credential_ref='private-tc',mode='read_only'
		WHERE tenant_id='lab' AND account_id='account-a'`); err != nil {
		t.Fatal(err)
	}
	scope := identity.Scope{Tenant: "lab", Project: "shared"}
	alternate := entry
	alternate.Name, alternate.Account, alternate.CredentialRef, alternate.ExpectedIdentity =
		"alternate", "account-b", "private-tc-alternate", "100000000005"
	entry.MismatchedCredentialCase = alternate.Name
	const alternateProfile = `{"credential_ref":"private-tc-alternate","credential_revision":12,"account_id":"100000000005","regions":["ap-guangzhou"],
		"access_key_id":"fixture-alternate-key","access_key_secret":"private-fixture-alternate-key"}`
	profilePath := filepath.Join(t.TempDir(), "alternate.json")
	if err := os.WriteFile(profilePath, []byte(alternateProfile), 0o600); err != nil {
		t.Fatal(err)
	}
	var revision int64
	if err := db.QueryRowContext(t.Context(), `SELECT credential_revision FROM cmp_cloud_accounts
		WHERE tenant_id='lab' AND account_id='account-a'`).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	primaryPath := versionedPreflightFixtureProfile(t, preflightFixtureProfiles(t)("CLOUD_MANAGER_TENCENT_PROFILE"), revision)
	getenv := preflightControllerProfiles(t, map[string]string{entry.CredentialRef: primaryPath, alternate.CredentialRef: profilePath})
	payload := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: []cloudPreflightCase{entry, alternate}})
	for _, scenario := range []struct {
		name, issue string
		calls       int
	}{
		{"approved-alternate", "", 5},
		{"alternate-rotated-during-identity-probe", "account_binding_changed", 5},
		{"stale-alternate-reference", "account_binding_unverified", 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			calls := 0
			vendor := preflightFixtureTransport(t, "", nil)
			wire := preflightRoundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				key := strings.Contains(req.Header.Get("Authorization"), "Credential=fixture-alternate-key/")
				action := req.Header.Get("X-TC-Action")
				if calls == 5 {
					if !key || action != "GetCallerIdentity" {
						t.Fatal("mismatched credential probe contacted a non-identity API")
					}
					if scenario.name == "alternate-rotated-during-identity-probe" {
						if _, err := db.ExecContext(req.Context(), `UPDATE cmp_cloud_accounts
							SET credential_ref='private-rotated-alternate', credential_revision=credential_revision+1
							WHERE tenant_id='lab' AND account_id='account-b'`); err != nil {
							t.Fatal(err)
						}
					}
				}
				if key && action == "GetCallerIdentity" {
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
						Body: io.NopCloser(strings.NewReader(fixtureIdentityResponse(provider.TencentCVM, alternate.ExpectedIdentity, false)))}, nil
				}
				return vendor.RoundTrip(req)
			})
			var output bytes.Buffer
			err := RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), scope, token, getenv, bytes.NewReader(payload), &output, wire)
			var report cloudPreflightReport
			passed := scenario.issue == ""
			if json.Unmarshal(output.Bytes(), &report) != nil || (err == nil) != passed || report.Passed != passed ||
				report.BindingIssue != scenario.issue || calls != scenario.calls {
				t.Fatalf("report = %+v, requests = %d, error = %v", report, calls, err)
			}
			if calls > 0 {
				probe := report.Cases[0].CredentialRejection
				if probe == nil || !probe.Passed || probe.IdentityRequests != 1 || probe.CredentialCase != alternate.Name ||
					report.Cases[1].CredentialRejection != nil {
					t.Fatalf("missing exact credential pairing: %+v", probe)
				}
			}
			if (report.Binding != nil) != passed || strings.Contains(output.String(), alternate.ExpectedIdentity) ||
				strings.Contains(output.String(), alternate.CredentialRef) || strings.Contains(output.String(), "fixture-alternate-key") {
				t.Fatal("binding was recorded on failure or the report leaked private data")
			}
		})
	}
}

func versionedPreflightFixtureProfile(t *testing.T, source string, revision int64) string {
	t.Helper()
	var profile cloud.PublicCloudProfile
	if err := cloud.LoadPrivateProfile(source, &profile); err != nil {
		t.Fatal(err)
	}
	profile.CredentialRevision = revision
	path := filepath.Join(t.TempDir(), "versioned-profile.json")
	if err := os.WriteFile(path, marshalReleasePreflightFixture(t, profile), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
