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

func checkSignedRedfishComponentPreflight(t *testing.T, db *sql.DB, scope identity.Scope, token string, f *releaseGateFixture,
	wire func(*http.Request, any) (int, any),
) {
	t.Helper()
	bmc, entry, source := newSitePreflightFixture(t, provider.Redfish, "session processors and memory and storage and network and firmware")
	entry.Account, entry.MaxRequests, entry.RedfishMemory = "rack", 30, fixtureRedfishMemorySpec()
	entry.RedfishProcessors = fixtureRedfishProcessorSpec()
	entry.RedfishStorage = fixtureRedfishStorageSpec()
	entry.RedfishNetwork = fixtureRedfishNetworkSpec()
	entry.RedfishFirmware = fixtureRedfishFirmwareSpec()
	var profile cloud.RedfishProfile
	if err := cloud.LoadPrivateProfile(source, &profile); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT credential_revision FROM cmp_cloud_accounts
		WHERE tenant_id=$1 AND account_id=$2`, scope.Tenant, entry.Account).Scan(&profile.CredentialRevision); err != nil {
		t.Fatal(err)
	}
	path := writeReleaseFixture(t, t.TempDir(), "redfish-components.json", marshalReleasePreflightFixture(t, profile))
	getenv := preflightControllerProfiles(t, map[string]string{entry.CredentialRef: path})
	makeManifest := func(entry cloudPreflightCase) []byte {
		t.Helper()
		return marshalReleasePreflightFixture(t, cloudPreflightManifest{
			Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: []cloudPreflightCase{entry},
		})
	}
	manifest := makeManifest(entry)
	admin := identity.NewAccountAdmin(db)
	collect := func(input []byte, wantIssue string, binding *cloudPreflightBindingSource) cloudPreflightReport {
		t.Helper()
		var output bytes.Buffer
		var err error
		if binding == nil {
			err = RunProjectCloudPreflight(t.Context(), admin, scope, token, getenv, bytes.NewReader(input), &output, nil)
		} else {
			err = runCloudPreflight(t.Context(), getenv, bytes.NewReader(input), &output, nil, binding)
		}
		var report cloudPreflightReport
		passed := wantIssue == ""
		if json.Unmarshal(output.Bytes(), &report) != nil || report.BindingIssue != wantIssue || report.Passed != passed || (err == nil) != passed {
			t.Fatalf("unexpected hardware component collection: %v %s", err, &output)
		}
		if strings.Contains(output.String(), fixtureRedfishSystemOne) || strings.Contains(output.String(), "private-dimm-serial") ||
			strings.Contains(output.String(), "private CPU socket") || strings.Contains(output.String(), "private-processor-serial") ||
			strings.Contains(output.String(), "private-drive-serial") || strings.Contains(output.String(), "02:30:40:50:60:70") ||
			strings.Contains(output.String(), "192.0.2.91") {
			t.Fatal("component collection exposed source identifiers")
		}
		return report
	}
	if rejected := collect(manifest, "account_binding_unverified", nil); len(rejected.Cases) != 0 || bmc.requests.Load() != 0 {
		t.Fatal("shared-project token reached Redfish component inventory")
	}
	firmwareOnly := entry
	firmwareOnly.RedfishMemory, firmwareOnly.RedfishProcessors, firmwareOnly.RedfishStorage, firmwareOnly.RedfishNetwork = nil, nil, nil, nil
	if rejected := collect(makeManifest(firmwareOnly), "account_binding_unverified", nil); len(rejected.Cases) != 0 || bmc.requests.Load() != 0 {
		t.Fatal("共享项目可绕过单独固件采证的账号归属检查")
	}
	setOwner := func(project string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), `UPDATE cmp_cloud_accounts SET project_id=$1 WHERE tenant_id=$2 AND account_id=$3`,
			project, scope.Tenant, entry.Account); err != nil {
			t.Fatal(err)
		}
	}
	setOwner(scope.Project)
	report := collect(manifest, "", nil)
	report.BuildRevision = f.policy.Revision
	f.policy.Until = report.FinishedAt
	server := serveReleaseFixture(t, *f, wire)
	verify := func(wantIssue string) {
		t.Helper()
		writeInventoryPreflightArchive(t, f, manifest, report)
		result, err := f.run(t, server, nil, nil)
		if (err == nil) != (wantIssue == "") || len(result.CloudPreflight) != 1 || result.CloudPreflight[0].Issue != wantIssue {
			t.Fatalf("unexpected release validation for component evidence: %+v %v", result, err)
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
	checkSignedRedfishProcessorCases(t, &report.Cases[0], verify)
	checkSignedRedfishStorageCases(t, &report.Cases[0], verify)
	checkSignedRedfishNetworkCases(t, &report.Cases[0], verify)
	checkSignedRedfishFirmwareCases(t, &report.Cases[0], verify)
	verify("")
	reads := 0
	binding := &cloudPreflightBindingSource{scope: scope, read: func(ctx context.Context, accounts []string) (identity.CloudAccountBindingSnapshot, error) {
		reads++
		if reads == 2 {
			setOwner("facilities")
		}
		return admin.ReadCloudAccountBindings(ctx, token, scope, accounts)
	}}
	if changed := collect(manifest, "account_binding_changed", binding); reads != 2 || changed.Binding != nil || len(changed.Cases) != 0 {
		t.Fatal("account transfer did not invalidate component coverage evidence")
	}
	verify("cloud_preflight_account_bindings_unverified")
}

func checkSignedRedfishFirmwareCases(t *testing.T, actual *cloudPreflightResult, verify func(string)) {
	t.Helper()
	firmware := actual.RedfishFirmware
	if firmware == nil || len(firmware.Systems) != 2 {
		t.Fatal("固件证据未覆盖两台批准设备")
	}
	first, second := firmware.Systems[0], firmware.Systems[1]
	for _, broken := range []*redfishFirmwarePreflightResult{
		nil,
		{Systems: []redfishFirmwareSystemObservation{first}},
		{Systems: []redfishFirmwareSystemObservation{first, first}},
		{Systems: []redfishFirmwareSystemObservation{first, {SystemSHA256: second.SystemSHA256}}},
		{Systems: []redfishFirmwareSystemObservation{first, {SystemSHA256: second.SystemSHA256, FirmwareSHA256: first.FirmwareSHA256}}},
		{Systems: []redfishFirmwareSystemObservation{first, {SystemSHA256: first.FirmwareSHA256, FirmwareSHA256: second.FirmwareSHA256}}},
	} {
		actual.RedfishFirmware = broken
		verify("cloud_preflight_cases_unverified")
	}
	actual.RedfishFirmware = firmware
}

func checkSignedRedfishNetworkCases(t *testing.T, actual *cloudPreflightResult, verify func(string)) {
	t.Helper()
	const unverified = "cloud_preflight_cases_unverified"
	network := actual.RedfishNetwork
	if network == nil || len(network.Systems) != 2 {
		t.Fatal("主机链路证据未覆盖全部批准设备")
	}
	first, second := network.Systems[0], network.Systems[1]
	for _, broken := range []*redfishNetworkPreflightResult{
		nil,
		{Systems: []redfishNetworkSystemObservation{first}},
		{Systems: []redfishNetworkSystemObservation{first, first}},
		{Systems: []redfishNetworkSystemObservation{first, {SystemSHA256: second.SystemSHA256}}},
		{Systems: []redfishNetworkSystemObservation{first, {
			SystemSHA256: releaseSHA256([]byte("unapproved-system")), Network: second.Network,
		}}},
	} {
		actual.RedfishNetwork = broken
		verify(unverified)
	}
	actual.RedfishNetwork = network
	for _, row := range network.Systems {
		observed := row.Network
		original := *observed
		observed.LinkUpSpeedMbps = nil
		verify(unverified)
		*observed = original
		observed.LinkUpSpeedMbps = new(*original.LinkUpSpeedMbps - 1)
		verify(unverified)
		*observed = original
		observed.LinkUp--
		observed.LinkDown++
		verify(unverified)
		*observed = original
		observed.Disabled++
		verify(unverified)
		*observed = original
	}
}

func checkSignedRedfishStorageCases(t *testing.T, actual *cloudPreflightResult, verify func(string)) {
	t.Helper()
	const unverified = "cloud_preflight_cases_unverified"
	storage := actual.RedfishStorage
	if storage == nil || len(storage.Systems) != 2 {
		t.Fatal("物理盘证据未覆盖批准的两台设备")
	}
	first, second := storage.Systems[0], storage.Systems[1]
	for _, broken := range []*redfishStoragePreflightResult{
		nil,
		{Systems: []redfishStorageSystemObservation{first}},
		{Systems: []redfishStorageSystemObservation{first, first}},
		{Systems: []redfishStorageSystemObservation{first, {SystemSHA256: second.SystemSHA256}}},
		{Systems: []redfishStorageSystemObservation{first, {
			SystemSHA256: releaseSHA256([]byte("unapproved-system")), Storage: second.Storage,
		}}},
	} {
		actual.RedfishStorage = broken
		verify(unverified)
	}
	actual.RedfishStorage = storage
	for _, row := range storage.Systems {
		observed := row.Storage
		original := *observed
		observed.RawCapacityBytes = new(uint64(1))
		verify(unverified)
		*observed = original
		observed.HealthyDrives--
		verify(unverified)
		*observed = original
		observed.HealthyDrives--
		observed.CriticalDrives++
		verify(unverified)
		*observed = original
	}
}

func checkSignedRedfishProcessorCases(t *testing.T, actual *cloudPreflightResult, verify func(string)) {
	t.Helper()
	const unverified = "cloud_preflight_cases_unverified"
	processors := actual.RedfishProcessors
	if processors == nil || len(processors.Systems) != 2 {
		t.Fatal("处理器证据未覆盖批准的两台设备")
	}
	first, second := processors.Systems[0], processors.Systems[1]
	for _, broken := range []*redfishProcessorPreflightResult{
		nil,
		{Systems: []redfishProcessorSystemObservation{first}},
		{Systems: []redfishProcessorSystemObservation{first, first}},
		{Systems: []redfishProcessorSystemObservation{first, {SystemSHA256: second.SystemSHA256}}},
		{Systems: []redfishProcessorSystemObservation{first, {
			SystemSHA256: releaseSHA256([]byte("unapproved-system")), Processors: second.Processors,
		}}},
	} {
		actual.RedfishProcessors = broken
		verify(unverified)
	}
	actual.RedfishProcessors = processors
	for _, row := range processors.Systems {
		p := row.Processors
		original := *p
		p.SummaryCount = new(p.Installed + 1)
		verify(unverified)
		*p = original
		p.Other++
		verify(unverified)
		*p = original
		p.Installed++
		verify(unverified)
		*p = original
		if p.Warning > 0 {
			p.LocatedFaults = 0
			verify(unverified)
			*p = original
		}
	}
}
