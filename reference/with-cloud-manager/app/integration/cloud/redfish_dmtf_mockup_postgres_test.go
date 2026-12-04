package cloudtest

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/inventory"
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
	server, reads := serveDMTFRackmount(t, mockup)
	db, api := setupBillingSummary(t)
	const ref = "fixture/dmtf-rackmount"
	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 2, Config: redfish.Config{
		Endpoint: server.URL, Site: "rackmount", UUID: dmtfRackmountService,
		User: dmtfMockupUsername, Password: dmtfMockupPassword,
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
	var assets inventory.Assets
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet,
		projectBudgetRoot+"/assets?kind=bare-metal&account=dmtf-bmc&region=rackmount", summaryAdmin, "", "", http.StatusOK), &assets)
	if len(assets.Items) != 1 || assets.Items[0].ID != dmtfRackmountSystem || assets.Items[0].Status != "on" {
		t.Fatal("DMTF physical server was not published in the project inventory")
	}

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
}

func serveDMTFRackmount(t *testing.T, dir string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	return serveDMTFDocuments(t, dir, []string{"", "Systems", "Systems/437XR1138R2", "Managers/BMC"}, nil)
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
