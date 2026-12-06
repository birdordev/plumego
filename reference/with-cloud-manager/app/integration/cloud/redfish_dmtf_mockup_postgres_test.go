package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

const dmtfRackmountService = "92384634-2938-2342-8820-489239905423"
const dmtfRackmountSystem = "38947555-7742-3448-3784-823347823834"
const dmtfMockupUsername = "fixture-dmtf-readonly"
const dmtfMockupPassword = "fixture-dmtf-local-password"

func TestAcceptanceRedfishDMTFRackmount(t *testing.T) {
	mockup := os.Getenv("CLOUD_MANAGER_TEST_REDFISH_MOCKUP_DIR")
	if mockup == "" {
		t.Skip("no DMTF rackmount mockup configured")
	}
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("DMTF mockup acceptance requires a PostgreSQL test database")
	}
	var phase atomic.Int32
	server, reads := serveDMTFDocuments(t, mockup, []string{"", "Systems", "Systems/437XR1138R2", "Managers/BMC"},
		func(path string, body []byte) ([]byte, int) {
			if path != "/redfish/v1/Managers/BMC" {
				return body, http.StatusOK
			}
			switch phase.Load() {
			case 1:
				return bytes.ReplaceAll(body, []byte(`"1.45.455b66-rev4"`), []byte(`"1.46.001-rev1"`)), http.StatusOK
			case 2:
				return nil, http.StatusTooManyRequests
			default:
				return body, http.StatusOK
			}
		})
	db, api := setupBillingSummary(t)
	const ref = "fixture/dmtf-rackmount"
	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 2, Config: redfish.Config{
		Endpoint: server.URL, Site: "rackmount", UUID: dmtfRackmountService,
		User: dmtfMockupUsername, Password: dmtfMockupPassword, InventoryFirmware: true,
		CAPEM:            string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		EndpointNetworks: []string{"127.0.0.1/32", "::1/128"},
	}}
	path := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"dmtf-bmc","provider":"redfish","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{
		{"verify-redfish", "tenant", "dmtf-bmc"},
		{"scan-redfish", "tenant", "dmtf-bmc", "rackmount", "bare-metal"},
	} {
		if err := cloud.RunRedfish(t.Context(), db, args, path, nil); err != nil {
			t.Fatal(err)
		}
	}
	const filter = "kind=bare-metal&account=dmtf-bmc&region=rackmount"
	checkRackmountFirmware(t, api, filter, "1.45.455b66-rev4")

	var output bytes.Buffer
	store := inventory.NewStore(db)
	args := []string{"tenant", "shared", "dmtf-bmc", "rackmount", dmtfRackmountSystem}
	before := reads.Load()
	if err := cloud.RunRedfishHardwareEvidence(t.Context(), store, args, summaryAdmin, path, &output); err == nil ||
		output.Len() != 0 || reads.Load() != before {
		t.Fatal("another project reached the rackmount fixture")
	}
	args[1] = "finance"
	if err := cloud.RunRedfishHardwareEvidence(t.Context(), store, args, summaryAdmin, path, &output); err != nil {
		t.Fatal(err)
	}
	var report cloud.RedfishHardwareEvidence
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Observation.ServiceUUID != dmtfRackmountService ||
		report.Observation.SystemUUID != dmtfRackmountSystem || report.Observation.RedfishVersion != "1.15.0" ||
		report.Observation.BIOSVersion != "P79 v1.45 (12/06/2017)" || report.Observation.PowerState != "on" ||
		!slices.Equal(report.Observation.BMCFirmware, []string{"1.45.455b66-rev4"}) {
		t.Fatalf("DMTF rackmount evidence did not preserve the device versions: %v", err)
	}
	for _, private := range []string{server.URL, dmtfMockupUsername, dmtfMockupPassword, summaryAdmin, "/redfish/"} {
		if bytes.Contains(output.Bytes(), []byte(private)) {
			t.Fatal("DMTF rackmount evidence included private transport details")
		}
	}
	checkPreflight := rackmountFirmwarePreflight(t, db, profile, path)
	checkPreflight("")
	phase.Store(1)
	checkPreflight("redfish_firmware_versions_unverified")
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts/dmtf-bmc/inventory-schedules", summaryAdmin, "",
		`{"kind":"bare-metal","region":"rackmount","interval_seconds":60,"enabled":true}`, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	checkRackmountFirmware(t, api, filter, "1.46.001-rev1")
	assertRackmountFirmwareHistoryAndExport(t, api, filter)

	phase.Store(2)
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
	waitSiteScheduleOutcome(t, db, schedule.ID, "throttled")
	checkRackmountFirmware(t, api, filter, "1.46.001-rev1")
}

func rackmountFirmwarePreflight(t *testing.T, db *sql.DB, profile cloud.RedfishProfile, profilePath string) func(string) {
	t.Helper()
	profilesPath := filepath.Join(filepath.Dir(profilePath), "controller-profiles.json")
	saveWorkloadProfile(t, profilesPath, map[string]string{profile.Ref: profilePath})
	manifest := fmt.Sprintf(`{"version":3,"tenant":"tenant","project":"finance","cases":[
	    {"name":"firmware","provider":"redfish","account":"dmtf-bmc","credential_ref":%q,"expected_identity":%q,
	     "region":"rackmount","kind":"bare-metal","minimum_objects":1,"max_requests":8,
	     "redfish_firmware":{"systems":[{"uuid":%q,"firmware":{"redfish_version":"1.15.0",
	       "bios_version":"P79 v1.45 (12/06/2017)","bmc_firmware_versions":["1.45.455b66-rev4"]}}]}}]}`,
		profile.Ref, profile.Identity(), dmtfRackmountSystem)
	return func(wantIssue string) {
		t.Helper()
		var output bytes.Buffer
		err := commands.RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), identity.Scope{Tenant: "tenant", Project: "finance"},
			summaryViewer, func(name string) string {
				if name == cloud.ControllerProfilesEnv {
					return profilesPath
				}
				return ""
			}, strings.NewReader(manifest), &output, nil)
		var report struct {
			Passed bool `json:"passed"`
			Cases  []struct {
				Issue    string `json:"issue"`
				Firmware struct {
					Systems []struct {
						Digest string `json:"firmware_sha256"`
					} `json:"systems"`
				} `json:"redfish_firmware"`
			} `json:"cases"`
		}
		if (err == nil) != (wantIssue == "") || json.Unmarshal(output.Bytes(), &report) != nil ||
			report.Passed != (wantIssue == "") || len(report.Cases) != 1 || report.Cases[0].Issue != wantIssue ||
			len(report.Cases[0].Firmware.Systems) != 1 || len(report.Cases[0].Firmware.Systems[0].Digest) != 64 {
			t.Fatalf("DMTF 固件验收期望 %q，错误=%v", wantIssue, err)
		}
		for _, private := range []string{dmtfRackmountSystem, "P79 v1.45 (12/06/2017)", "1.45.455b66-rev4", "1.46.001-rev1", "/redfish/"} {
			if bytes.Contains(output.Bytes(), []byte(private)) {
				t.Fatal("固件专项报告包含设备标识、版本原文或管理路径")
			}
		}
	}
}

func matchesRackmountFirmware(details *provider.BareMetalDetails, bmc string) bool {
	if details == nil || details.Firmware == nil {
		return false
	}
	version := details.Firmware
	return version.RedfishVersion == "1.15.0" && version.BIOSVersion == "P79 v1.45 (12/06/2017)" &&
		slices.Equal(version.BMCFirmware, []string{bmc})
}

func checkRackmountFirmware(t *testing.T, api http.Handler, filter, bmc string) {
	t.Helper()
	for _, search := range []string{"p79 v1.45", strings.ToUpper(bmc), "1.15.0"} {
		var assets inventory.Assets
		result := scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+"/assets?"+filter+"&q="+url.QueryEscape(search),
			summaryViewer, "", "", http.StatusOK)
		testsupport.DecodeProjectData(t, result, &assets)
		if len(assets.Items) != 1 || assets.Items[0].ID != dmtfRackmountSystem || assets.Items[0].Status != "on" ||
			!matchesRackmountFirmware(assets.Items[0].BareMetal, bmc) {
			t.Fatalf("机架设备的版本摘要或搜索不匹配: %q", search)
		}
		for _, private := range []string{"/redfish/", dmtfMockupUsername, dmtfMockupPassword} {
			if bytes.Contains(result.Body.Bytes(), []byte(private)) {
				t.Fatal("资产接口暴露私有管理路径或凭据")
			}
		}
	}
	var other inventory.Assets
	otherProject := strings.Replace(projectBudgetRoot, "/finance", "/shared", 1)
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, otherProject+"/assets?"+filter+"&q="+bmc,
		summaryAdmin, "", "", http.StatusOK), &other)
	if len(other.Items) != 0 {
		t.Fatal("未授权项目通过固件版本搜索发现了设备")
	}
}

func assertRackmountFirmwareHistoryAndExport(t *testing.T, api http.Handler, filter string) {
	t.Helper()
	const before = "1.45.455b66-rev4"
	const after = "1.46.001-rev1"
	for _, version := range []string{before, after} {
		var changes inventory.Changes
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+"/assets/changes?"+filter+"&q="+version,
			summaryViewer, "", "", http.StatusOK), &changes)
		if !slices.ContainsFunc(changes.Items, func(change inventory.Change) bool {
			return change.AssetID == dmtfRackmountSystem && matchesRackmountFirmware(change.PreviousBareMetal, before) &&
				matchesRackmountFirmware(change.BareMetal, after)
		}) {
			t.Fatalf("用版本 %s 搜索没有找到固件变更历史", version)
		}
	}
	for _, route := range []string{"/assets/export", "/assets/export-large"} {
		base := projectBudgetRoot + route + "?" + filter
		result := scheduleResponse(t, api, http.MethodGet, base+"&include_firmware=true&q="+after, summaryViewer, "", "", http.StatusOK)
		rows, err := csv.NewReader(bytes.NewReader(result.Body.Bytes())).ReadAll()
		if err != nil || len(rows) != 2 || len(rows[0]) < 3 || len(rows[0]) != len(rows[1]) ||
			!slices.Equal(rows[0][len(rows[0])-3:], []string{"redfish_version", "bios_version", "bmc_firmware_versions"}) ||
			!slices.Equal(rows[1][len(rows[1])-3:], []string{"1.15.0", "P79 v1.45 (12/06/2017)", after}) {
			t.Fatalf("CSV %s 没有导出正确版本: %v", route, err)
		}
		legacy := scheduleResponse(t, api, http.MethodGet, base, summaryViewer, "", "", http.StatusOK)
		if strings.Contains(legacy.Body.String(), "bmc_firmware_versions") {
			t.Fatal("未选择固件摘要的 CSV 增加了列")
		}
		scheduleResponse(t, api, http.MethodGet, base+"&include_firmware=yes", summaryViewer, "", "", http.StatusBadRequest)
		scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+route+"?kind=instance&include_firmware=true",
			summaryViewer, "", "", http.StatusBadRequest)
	}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var out bytes.Buffer
	if err := commands.RunAssetsClient(t.Context(), []string{"export", "tenant", "finance", "--kind", "bare-metal",
		"--account", "dmtf-bmc", "--q", after, "--include-firmware"}, server.URL, summaryViewer, &out, server.Client().Transport); err != nil ||
		!strings.Contains(out.String(), "bmc_firmware_versions") || !strings.Contains(out.String(), after) {
		t.Fatalf("CLI 固件 CSV 导出失败: %v", err)
	}
}

func serveDMTFDocuments(t *testing.T, dir string, paths []string, response func(string, []byte) ([]byte, int)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	documents := make(map[string][]byte, len(paths))
	for _, path := range paths {
		body, err := root.ReadFile(filepath.Join(path, "index.json"))
		if err != nil {
			t.Fatal(err)
		}
		documents["/redfish/v1/"+path] = body
	}
	reads := new(atomic.Int32)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		user, password, authorized := r.BasicAuth()
		serviceRoot := r.URL.Path == "/redfish/v1/"
		if r.Method != http.MethodGet || (serviceRoot && r.Header.Get("Authorization") != "") ||
			(!serviceRoot && (!authorized || user != dmtfMockupUsername || password != dmtfMockupPassword)) {
			t.Error("unexpected DMTF mockup method or identity")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, ok := documents[r.URL.RequestURI()]
		if !ok {
			t.Error("unexpected resource request to the DMTF mockup")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		status := http.StatusOK
		if response != nil {
			body, status = response(r.URL.Path, body)
		}
		w.Header().Set("Content-Type", "application/json")
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "5")
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server, reads
}
