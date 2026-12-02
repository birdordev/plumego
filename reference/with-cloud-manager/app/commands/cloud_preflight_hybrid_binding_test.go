package commands

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/identity"
)

func testProjectPreflightHybridBinding(t *testing.T, db *sql.DB, token string) {
	t.Helper()
	cases := preflightHybridCases()
	cases[0].Account, cases[1].Account = "aws-lab", "openstack-lab"
	const revision = 6
	for _, entry := range cases {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_cloud_accounts
			(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode,credential_revision)
			VALUES ('lab',$1,'owner',$2,$3,$4,'read_only',$5)`, entry.Account, entry.Provider, entry.ExpectedIdentity, entry.CredentialRef, revision); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id)
		VALUES ('lab','aws-lab','shared'),('lab','openstack-lab','shared')`); err != nil {
		t.Fatal(err)
	}
	getenv := preflightControllerProfiles(t, preflightHybridProfiles(t))
	for _, tc := range []struct {
		project, issue string
		calls          int32
		revoke         bool
	}{
		{project: "denied", issue: "account_binding_unverified"},
		{project: "shared", calls: 7},
		{project: "shared", calls: 7, issue: "account_binding_changed", revoke: true},
	} {
		scope := identity.Scope{Tenant: "lab", Project: tc.project}
		payload := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: cases})
		var requests atomic.Int32
		vendors := preflightHybridTransport(t, "", &requests)
		transport := preflightRoundTrip(func(req *http.Request) (*http.Response, error) {
			if tc.revoke && req.URL.Host == "nova.example.invalid" && req.URL.Query().Get("marker") == "opaque-next" {
				if _, err := db.ExecContext(req.Context(), `DELETE FROM cmp_cloud_account_grants
					WHERE tenant_id='lab' AND project_id='shared' AND account_id='openstack-lab'`); err != nil {
					return nil, err
				}
			}
			return vendors.RoundTrip(req)
		})
		var output bytes.Buffer
		err := RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), scope, token, getenv, bytes.NewReader(payload), &output, transport)
		var report cloudPreflightReport
		passed := tc.issue == ""
		if json.Unmarshal(output.Bytes(), &report) != nil || (err == nil) != passed ||
			report.Passed != passed || report.BindingIssue != tc.issue || requests.Load() != tc.calls {
			t.Fatalf("report = %+v, requests = %d, error = %v", report, requests.Load(), err)
		}
		if (report.Binding != nil) != passed {
			t.Fatalf("unexpected project binding: %+v", report.Binding)
		}
		if passed && (report.Binding.Revisions["aws-lab"] != revision || report.Binding.Revisions["openstack-lab"] != revision) {
			t.Fatalf("missing project credential revisions: %+v", report.Binding)
		}
		for _, entry := range cases {
			if strings.Contains(output.String(), entry.ExpectedIdentity) || strings.Contains(output.String(), entry.CredentialRef) {
				t.Fatal("report disclosed the site identity or credential reference")
			}
		}
	}
}
