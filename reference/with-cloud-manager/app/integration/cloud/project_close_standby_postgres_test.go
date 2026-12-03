package cloudtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/pgstandby"
)

func TestAcceptanceProjectCloseRequiresPrimary(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_FAILOVER") != "1" {
		t.Skip("set CLOUD_MANAGER_TEST_FAILOVER=1 to run the PostgreSQL standby drill")
	}
	primary, standby, _ := newPITRClusters(t)
	db := primary.start(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	seedBillingSummaryScope(t, db)
	seedBillingSummary(t, db)
	store := billing.NewStore(db)
	manifest, _ := seedProjectAllocationClose(t, db, store)
	if report, err := store.VerifyProjectCloseAsAdmin(t.Context(), summaryAdmin, manifest); err != nil || !report.Passed {
		t.Fatalf("current project close on primary: %+v %v", report, err)
	}
	replica := startCloudFailoverReplica(t, primary, standby, "billing_close")
	standbyStore := billing.NewStore(replica)
	if _, err := standbyStore.Get(t.Context(), summaryAdmin, billing.Key{Tenant: manifest.Tenant, Project: manifest.Project,
		Account: manifest.Accounts[0].Account, Period: manifest.Period, Source: manifest.Source}, 0); err != nil {
		t.Fatalf("standby does not have the report: %v", err)
	}
	if _, err := standbyStore.VerifyProjectClose(t.Context(), manifest); !errors.Is(err, pgstandby.ErrPrimaryRequired) {
		t.Fatalf("standby returned a close verification: %v", err)
	}
	api, err := routers.NewAPI(replica, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, projectClosePath, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+summaryAdmin)
	req.Header.Set("Content-Type", "application/json")
	assertCloseResponse(t, api, req, http.StatusServiceUnavailable)
}
