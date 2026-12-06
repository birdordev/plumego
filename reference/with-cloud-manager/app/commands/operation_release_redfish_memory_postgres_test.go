package commands

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func checkSignedRedfishMemoryPreflight(t *testing.T, db *sql.DB, scope identity.Scope, token string, f *releaseGateFixture,
	wire func(*http.Request, any) (int, any),
) {
	t.Helper()
	bmc, entry, source := newSitePreflightFixture(t, provider.Redfish, "session memory")
	entry.Account, entry.MaxRequests, entry.RedfishMemory = "rack", 11, fixtureRedfishMemorySpec()
	var profile cloud.RedfishProfile
	if err := cloud.LoadPrivateProfile(source, &profile); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT credential_revision FROM cmp_cloud_accounts
		WHERE tenant_id=$1 AND account_id=$2`, scope.Tenant, entry.Account).Scan(&profile.CredentialRevision); err != nil {
		t.Fatal(err)
	}
	path := writeReleaseFixture(t, t.TempDir(), "redfish-memory.json", marshalReleasePreflightFixture(t, profile))
	getenv := preflightControllerProfiles(t, map[string]string{entry.CredentialRef: path})
	manifest := marshalReleasePreflightFixture(t, cloudPreflightManifest{
		Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: []cloudPreflightCase{entry},
	})
	admin := identity.NewAccountAdmin(db)
	collect := func(wantIssue string, binding *cloudPreflightBindingSource) cloudPreflightReport {
		t.Helper()
		var output bytes.Buffer
		var err error
		if binding == nil {
			err = RunProjectCloudPreflight(t.Context(), admin, scope, token, getenv, bytes.NewReader(manifest), &output, nil)
		} else {
			err = runCloudPreflight(t.Context(), getenv, bytes.NewReader(manifest), &output, nil, binding)
		}
		var report cloudPreflightReport
		passed := wantIssue == ""
		if json.Unmarshal(output.Bytes(), &report) != nil || report.BindingIssue != wantIssue || report.Passed != passed || (err == nil) != passed {
			t.Fatalf("unexpected memory collection: %v %s", err, &output)
		}
		if strings.Contains(output.String(), fixtureRedfishSystemOne) || strings.Contains(output.String(), "private-dimm-serial") {
			t.Fatal("memory collection exposed source identifiers")
		}
		return report
	}
	if rejected := collect("account_binding_unverified", nil); len(rejected.Cases) != 0 || bmc.requests.Load() != 0 {
		t.Fatal("shared-project token reached Redfish memory inventory")
	}
	setOwner := func(project string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), `UPDATE cmp_cloud_accounts SET project_id=$1 WHERE tenant_id=$2 AND account_id=$3`,
			project, scope.Tenant, entry.Account); err != nil {
			t.Fatal(err)
		}
	}
	setOwner(scope.Project)
	report := collect("", nil)
	report.BuildRevision = f.policy.Revision
	f.policy.Until = report.FinishedAt
	server := serveReleaseFixture(t, *f, wire)
	verify := func(wantIssue string) {
		t.Helper()
		writeInventoryPreflightArchive(t, f, manifest, report)
		result, err := f.run(t, server, nil, nil)
		if (err == nil) != (wantIssue == "") || len(result.CloudPreflight) != 1 || result.CloudPreflight[0].Issue != wantIssue {
			t.Fatalf("unexpected release validation for memory evidence: %+v %v", result, err)
		}
	}
	verify("")
	memory := report.Cases[0].RedfishMemory
	if memory == nil || len(memory.Systems) != 2 {
		t.Fatal("memory evidence did not cover both systems")
	}
	for _, broken := range []*redfishMemoryPreflightResult{
		nil,
		{Systems: []redfishMemorySystemObservation{memory.Systems[0]}},
		{Systems: []redfishMemorySystemObservation{memory.Systems[0], memory.Systems[0]}},
		{Systems: []redfishMemorySystemObservation{memory.Systems[0], {SystemSHA256: memory.Systems[1].SystemSHA256}}},
		{Systems: []redfishMemorySystemObservation{memory.Systems[0], {
			SystemSHA256: releaseSHA256([]byte("unapproved-system")), Memory: memory.Systems[1].Memory,
		}}},
	} {
		report.Cases[0].RedfishMemory = broken
		verify("cloud_preflight_cases_unverified")
	}
	report.Cases[0].RedfishMemory = memory
	for i := range memory.Systems {
		evidence := memory.Systems[i].Memory
		before := evidence.InstalledMiB
		evidence.InstalledMiB = new(uint64(1))
		verify("cloud_preflight_cases_unverified")
		evidence.InstalledMiB = before
		if evidence.LocatedFaults > 0 {
			located := evidence.LocatedFaults
			evidence.LocatedFaults = 0
			verify("cloud_preflight_cases_unverified")
			evidence.LocatedFaults = located
		}
	}
	verify("")
	reads := 0
	binding := &cloudPreflightBindingSource{scope: scope, read: func(ctx context.Context, accounts []string) (identity.CloudAccountBindingSnapshot, error) {
		reads++
		if reads == 2 {
			setOwner("facilities")
		}
		return admin.ReadCloudAccountBindings(ctx, token, scope, accounts)
	}}
	if changed := collect("account_binding_changed", binding); reads != 2 || changed.Binding != nil || len(changed.Cases) != 0 {
		t.Fatal("account transfer did not invalidate memory coverage evidence")
	}
	verify("cloud_preflight_account_bindings_unverified")
}
