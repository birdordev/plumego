package cloudtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
)

func TestAssetCapacityClientWithExportPressure(t *testing.T) {
	requireAssetCapacity(t)
	_, _, db := startAssetCapacity(t)
	seedAssetCapacityIsolation(t, db)
	seedExportPressureTenant(t, db)
	replicas := make([]http.Handler, 2)
	for i := range replicas {
		api, err := routers.NewAPI(db, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		replicas[i] = api
	}
	revision := strings.Repeat("a", 40)
	var requests atomic.Uint32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, revision)
		replicas[requests.Add(1)%2].ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	manifest := exportPressureWorkload(t, revision)
	var output bytes.Buffer
	err := commands.RunAssetCapacityClient(t.Context(), []string{"bench", "ops"}, server.URL, assetCapacityToken, exportPressureToken,
		bytes.NewReader(manifest), &output, server.Client().Transport)
	var evidence commands.AssetCapacityEvidence
	if readErr := json.Unmarshal(output.Bytes(), &evidence); err != nil || readErr != nil ||
		!evidence.ThresholdMet || evidence.ExportPressure == nil || !evidence.ExportPressure.ThresholdMet || len(evidence.ExportPressure.Attempts) != 6 ||
		len(evidence.Cases) != 3 {
		t.Fatalf("target export pressure failed: run=%v decode=%v report=%s", err, readErr, output.String())
	}
	for _, sample := range evidence.Cases {
		if sample.Succeeded != 2000 || sample.P95MS <= 0 || sample.P95MS > 250 {
			t.Errorf("incomplete query load: %+v", sample)
		}
		t.Logf("%s: %d queries, p95 %.2f ms", sample.Name, sample.Succeeded, sample.P95MS)
	}
	t.Logf("export attempts: %+v", evidence.ExportPressure.Attempts)
	for _, secret := range []string{assetCapacityToken, exportPressureToken, "end-of-fleet needle", "i-00500"} {
		if bytes.Contains(output.Bytes(), []byte(secret)) {
			t.Fatal("export capacity output included a credential or a fixture identity")
		}
	}
}

func exportPressureWorkload(t *testing.T, revision string) []byte {
	t.Helper()
	accounts := make([]string, 0, 49)
	peerAccounts := make([]string, 0, 50)
	for i := 1; i <= 50; i++ {
		if i != 49 {
			accounts = append(accounts, fmt.Sprintf("account-%d", i))
		}
		peerAccounts = append(peerAccounts, fmt.Sprintf("export-account-%d", i))
	}
	encode := func(accounts []string) string {
		data, err := json.Marshal(accounts)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	manifest := fmt.Sprintf(`{
	  "tenant":"bench","project":"ops","api_revision":%q,"requests_per_second":200,"duration_seconds":30,
	  "workers":16,"maximum_p95_ms":250,"cases":[
	    {"name":"first","kind":"instance","limit":50,"expected_items":50,"allowed_projects":["ops","shared"]},
	    {"name":"rare","kind":"instance","q":"needle","limit":50,"expected_items":1},
	    {"name":"private","kind":"instance","account":"account-49","limit":50,"expected_items":0}],
	  "export_pressure":{"peer_tenant":"exports","peer_project":"heavy",
	    "primary":{"expected_csv_rows":98000,"expected_cmdb_rows":98000,"allowed_accounts":%s,"allowed_projects":["ops","shared"],
	      "required_asset":{"account":"account-50","region":"region-4","kind":"instance","id":"i-00500","name":"end-of-fleet needle"}},
	    "peer":{"expected_csv_rows":100000,"expected_cmdb_rows":100000,"allowed_accounts":%s,"allowed_projects":["heavy"],
	      "required_asset":{"account":"export-account-50","region":"region-4","kind":"instance","id":"i-00500","name":"export tenant end-of-fleet needle"}},
	    "cases":[
	      {"name":"primary-csv","actor":"primary","format":"csv","offset_ms":1000},
	      {"name":"peer-csv-a","actor":"peer","format":"csv","offset_ms":1000},
	      {"name":"peer-csv-b","actor":"peer","format":"csv","offset_ms":1000},
	      {"name":"primary-cmdb","actor":"primary","format":"cmdb","offset_ms":6500},
	      {"name":"peer-cmdb-a","actor":"peer","format":"cmdb","offset_ms":6500},
	      {"name":"peer-cmdb-b","actor":"peer","format":"cmdb","offset_ms":6500}]}}`, revision, encode(accounts), encode(peerAccounts))
	return []byte(manifest)
}
