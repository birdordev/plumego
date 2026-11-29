package cloudtest

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

func checkSignedCapacityInventoryContinuity(t *testing.T, db *sql.DB, server *httptest.Server, fixture *powerFixture, parked string,
	op operations.Operation, capacity capacityReleaseFixture, since, until time.Time,
) {
	t.Helper()
	capacity.RequireInventoryContinuity = true
	verify := func(snapshot capacityReleaseFixture, issue string) {
		t.Helper()
		args, signed := operationReleaseFixture(t, server.URL, fixture.provider, op, snapshot.From, until, operationReleaseFixtureOptions{Capacity: &snapshot})
		verifyCapacityRelease(t, server, args, signed, issue)
	}
	verify(capacity, "")

	var archived struct {
		Inventory struct {
			Rounds []struct {
				Providers []struct {
					Sample struct {
						ScopeBindingFingerprint string `json:"scope_binding_fingerprint"`
					} `json:"sample"`
				} `json:"providers"`
			} `json:"rounds"`
		} `json:"inventory"`
	}
	if err := json.Unmarshal(capacity.AssetReport, &archived); err != nil || len(archived.Inventory.Rounds) < 3 ||
		len(archived.Inventory.Rounds[0].Providers) != 1 {
		t.Fatalf("could not find archived inventory samples: %v", err)
	}
	binding := archived.Inventory.Rounds[0].Providers[0].Sample.ScopeBindingFingerprint
	if !inventory.ValidFreshnessScopeBindingFingerprint(binding) {
		t.Fatal("initial sample did not record the inventory binding")
	}
	mixed := capacity
	mixed.AssetReport = []byte(strings.Replace(string(mixed.AssetReport), binding, "scope-binding-v1:"+strings.Repeat("a", 64), 1))
	verify(mixed, "asset_report_mismatch")

	pitrExec(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
		WHERE (tenant_id,account_id)=('tenant',$1)`, fixture.provider)
	verify(capacity, "inventory_binding_changed")
	store := inventory.NewStore(db)
	scanCapacityReleaseInventory(t, store, fixture, parked, 2)
	current, err := store.Freshness(t.Context(), pitrServiceToken, inventory.FreshnessQuery{Tenant: "tenant", Project: "project",
		Provider: fixture.provider, Window: inventory.DefaultFreshnessWindow, Limit: 1, ScopeFingerprint: true, RepeatSince: since})
	if err != nil || current.RepeatSummary == nil || current.RepeatSummary.CompletedTwice != 1 || current.Summary.Fresh != 1 ||
		!inventory.ValidFreshnessScopeBindingFingerprint(current.ScopeBindingFingerprint) || current.ScopeBindingFingerprint == binding {
		t.Fatalf("new credential did not complete two fresh scans with a new binding: %+v %v", current, err)
	}
	verify(capacity, "inventory_binding_changed")
}
