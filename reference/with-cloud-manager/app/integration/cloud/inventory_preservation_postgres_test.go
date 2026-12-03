package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

func captureInventoryPreservationFixture(t *testing.T, db *sql.DB, bearer string, observed []inventory.Asset) func(...string) {
	t.Helper()
	first, second := observed[0], observed[1]
	sentinels := []inventory.PreservationAsset{
		{Name: "first", Provider: first.Provider, Account: first.Account, Region: first.Region, Kind: first.Kind, AssetID: first.ID},
		{Name: "second", Provider: second.Provider, Account: second.Account, Region: second.Region, Kind: second.Kind, AssetID: second.ID},
	}
	payload, err := json.Marshal(map[string]any{"version": 1, "tenant": "tenant", "project": "project", "assets": sentinels})
	if err != nil {
		t.Fatal(err)
	}
	store := inventory.NewStore(db)
	args := []string{"tenant", "project"}
	if !cloudmanager.ValidCommand(append([]string{"verify-inventory-preservation"}, args...)) {
		t.Fatal("preservation baseline command was not registered")
	}
	var baseline bytes.Buffer
	if err := commands.RunInventoryPreservation(t.Context(), store, args, bearer, bytes.NewReader(payload), &baseline); err != nil {
		t.Fatalf("capture preservation baseline: %v: %s", err, &baseline)
	}
	if err := commands.RunInventoryPreservation(t.Context(), store, args, "invalid-fixture-token", bytes.NewReader(payload), &bytes.Buffer{}); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("preservation baseline allowed an invalid token: %v", err)
	}
	otherProject := bytes.Replace(payload, []byte(`"project":"project"`), []byte(`"project":"other-project"`), 1)
	if err := commands.RunInventoryPreservation(t.Context(), store, []string{"tenant", "other-project"}, bearer, bytes.NewReader(otherProject),
		&bytes.Buffer{}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("preservation baseline allowed an unauthorized project: %v", err)
	}
	file := filepath.Join(t.TempDir(), "baseline.json")
	if err := os.WriteFile(file, baseline.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(baseline.Bytes())
	args = append(args, "--baseline", file)
	if !cloudmanager.ValidCommand(append([]string{"verify-inventory-preservation"}, args...)) {
		t.Fatal("preservation verification command was not registered")
	}
	return func(expected ...string) {
		t.Helper()
		var output bytes.Buffer
		err := commands.RunInventoryPreservation(t.Context(), store, args, bearer, bytes.NewReader(payload), &output)
		var report struct {
			ThresholdMet   bool   `json:"threshold_met"`
			BaselineSHA256 string `json:"baseline_sha256"`
			Findings       []struct {
				State        string `json:"state"`
				RemovedCount int64  `json:"removed_count"`
				Current      bool   `json:"current"`
			} `json:"findings"`
		}
		if parseErr := json.Unmarshal(output.Bytes(), &report); parseErr != nil || len(report.Findings) != len(expected) ||
			report.BaselineSHA256 != hex.EncodeToString(hash[:]) {
			t.Fatalf("invalid preservation report: %v: %v: %s", err, parseErr, &output)
		}
		passed := true
		for i, want := range expected {
			finding := report.Findings[i]
			if finding.State != want {
				t.Fatalf("sentinel %d state = %s, want %s: %s", i, finding.State, want, &output)
			}
			if want == "removal_history_changed" && (!finding.Current || finding.RemovedCount != 1) {
				t.Fatalf("restored sentinel lost removal history: %s", &output)
			}
			passed = passed && want == "preserved"
		}
		if report.ThresholdMet != passed || (err == nil) != passed {
			t.Fatalf("wrong preservation exit status: %v: %s", err, &output)
		}
	}
}

func injectRestoredInventoryRemoval(t *testing.T, db *sql.DB, asset inventory.Asset) {
	t.Helper()
	const adjust = `UPDATE cmp_inventory_objects AS o SET removed_at=CASE WHEN $5 THEN clock_timestamp() END FROM cmp_inventory_scopes AS s
		WHERE (s.tenant_id,s.account_id,s.region,s.kind)=('tenant',$1,$2,$3) AND (o.scope_id,o.external_id)=(s.scope_id,$4)`
	pitrExec(t, db, adjust, asset.Account, asset.Region, asset.Kind, asset.ID, true)
	pitrExec(t, db, adjust, asset.Account, asset.Region, asset.Kind, asset.ID, false)
}

func replaceInventoryDiscovery(t *testing.T, db *sql.DB, asset inventory.Asset) {
	t.Helper()
	pitrExec(t, db, `UPDATE cmp_inventory_history AS h SET event_id=gen_random_uuid() FROM cmp_inventory_scopes AS s
		WHERE (s.tenant_id,s.account_id,s.region,s.kind)=('tenant',$1,$2,$3) AND (h.scope_id,h.external_id)=(s.scope_id,$4)
			AND h.action='discovered'`, asset.Account, asset.Region, asset.Kind, asset.ID)
}
