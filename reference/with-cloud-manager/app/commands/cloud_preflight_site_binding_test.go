package commands

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func testProjectPreflightSiteBinding(t *testing.T, db *sql.DB, token string) {
	t.Helper()
	vm, vmEntry, vmPath := newSitePreflightFixture(t, provider.VSphere, "")
	bmc, bmcEntry, bmcPath := newSitePreflightFixture(t, provider.Redfish, "")
	vmEntry.Account, bmcEntry.Account = "vcenter-lab", "bmc-lab"
	cases := []cloudPreflightCase{vmEntry, bmcEntry}
	const revision = 18
	var profile cloud.RedfishProfile
	if err := cloud.LoadPrivateProfile(bmcPath, &profile); err != nil {
		t.Fatal(err)
	}
	profile.CredentialRevision = revision
	if err := os.WriteFile(bmcPath, marshalReleasePreflightFixture(t, profile), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, entry := range cases {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_cloud_accounts
			(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode,credential_revision)
			VALUES ('lab',$1,'owner',$2,$3,$4,'read_only',$5)`, entry.Account, entry.Provider, entry.ExpectedIdentity, entry.CredentialRef, revision); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id)
		VALUES ('lab','vcenter-lab','shared'),('lab','bmc-lab','shared')`); err != nil {
		t.Fatal(err)
	}
	getenv := preflightControllerProfiles(t, map[string]string{vmEntry.CredentialRef: vmPath, bmcEntry.CredentialRef: bmcPath})
	for _, project := range []string{"denied", "shared"} {
		scope := identity.Scope{Tenant: "lab", Project: project}
		payload := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: cases})
		var output bytes.Buffer
		err := RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), scope, token, getenv, bytes.NewReader(payload), &output, nil)
		var report cloudPreflightReport
		if json.Unmarshal(output.Bytes(), &report) != nil {
			t.Fatalf("project site preflight did not produce a report: %v", err)
		}
		if project == "denied" {
			if err == nil || report.Passed || report.BindingIssue != "account_binding_unverified" || vm.requests.Load() != 0 || bmc.requests.Load() != 0 {
				t.Fatalf("project without a grant reached a private site: %+v, %v", report, err)
			}
			continue
		}
		if err != nil || !report.Passed || report.Binding == nil || report.Binding.Revisions[vmEntry.Account] != revision ||
			report.Binding.Revisions[bmcEntry.Account] != revision || vm.requests.Load() != 8 || bmc.requests.Load() != 5 ||
			vm.logouts.Load() != 1 || vm.destroyed.Load() != 1 {
			t.Fatalf("shared site reported incorrect binding or request counts: %+v, %v", report, err)
		}
		for _, entry := range cases {
			if strings.Contains(output.String(), entry.ExpectedIdentity) || strings.Contains(output.String(), entry.CredentialRef) {
				t.Fatal("site preflight disclosed a private identity or credential reference")
			}
		}
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE (tenant_id,account_id)=('lab',$1)`, bmcEntry.Account); err != nil {
		t.Fatal(err)
	}
	scope := identity.Scope{Tenant: "lab", Project: "shared"}
	payload := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: []cloudPreflightCase{bmcEntry}})
	var output bytes.Buffer
	before := bmc.requests.Load()
	err := RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), scope, token, getenv, bytes.NewReader(payload), &output, nil)
	var report cloudPreflightReport
	if err == nil || json.Unmarshal(output.Bytes(), &report) != nil || report.Passed || report.Binding != nil ||
		len(report.Cases) != 1 || report.Cases[0].Issue != "profile_revision_mismatch" || bmc.requests.Load() != before {
		t.Fatalf("project preflight accepted stale BMC credentials: %+v, %v", report, err)
	}
}
