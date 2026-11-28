package cloudtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInventoryRepeatCompletion(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	var since time.Time
	if err := db.QueryRowContext(t.Context(), "SELECT clock_timestamp()").Scan(&since); err != nil {
		t.Fatal(err)
	}
	since = since.UTC()
	stamp := since.Format(time.RFC3339Nano)
	accountPath := freshnessPath + "?account=tc"
	repeatPath := accountPath + "&scope_fingerprint=true&repeat_since=" + stamp
	for _, invalid := range []string{
		accountPath + "&repeat_since=" + stamp,
		accountPath + "&scope_fingerprint=true&repeat_since=" + since.Add(time.Hour).Format(time.RFC3339Nano),
		accountPath + "&scope_fingerprint=true&repeat_since=2026-11-28T08:00:00.000000001Z",
	} {
		requireFreshnessStatus(t, freshnessRequest(t, handler, invalid, freshnessToken), http.StatusBadRequest)
	}
	execFreshness(t, db, `INSERT INTO cmp_inventory_scopes
		(tenant_id,account_id,region,kind,credential_revision,lease_until,running,completed_at,completed_credential_revision)
		VALUES ('lab','tc','ap-test','instance',1,now(),false,now(),1)`)
	if report := getFreshnessReport(t, handler, accountPath); report.RepeatSummary != nil || report.Summary.Fresh != 1 {
		t.Fatalf("legacy freshness report changed: %+v", report)
	}
	baseline := assertInventoryRepeat(t, handler, repeatPath, since, 0, 0, 1)
	store := inventory.NewStore(db)
	key := inventory.Key{Tenant: "lab", Account: "tc", Region: "ap-test", Kind: provider.Instance}
	claim := startFreshnessScan(t, store, key)
	partial, done, err := store.ScanPage(t.Context(), claim, freshnessDiscovery{next: "next-page"})
	if err != nil || done {
		t.Fatalf("could not prepare partial scan: done=%t error=%v", done, err)
	}
	assertInventoryRepeat(t, handler, repeatPath, since, 0, 0, 1)
	execFreshness(t, db, `ALTER TABLE cmp_inventory_scopes ADD CONSTRAINT fixture_reject_tracked_completion CHECK (tracked_completed_at IS NULL)`)
	if _, _, err := store.ScanPage(t.Context(), partial, freshnessDiscovery{}); err == nil {
		t.Fatal("completion unexpectedly survived the injected write failure")
	}
	assertInventoryRepeat(t, handler, repeatPath, since, 0, 0, 1)
	execFreshness(t, db, `ALTER TABLE cmp_inventory_scopes DROP CONSTRAINT fixture_reject_tracked_completion`)
	finishFreshnessScan(t, store, partial)
	first := assertInventoryRepeat(t, handler, repeatPath, since, 0, 1, 0)
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	checkInventoryRepeatCLI(t, server, stamp, false)

	finishFreshnessScan(t, store, startFreshnessScan(t, store, key))
	twice := assertInventoryRepeat(t, handler, repeatPath, since, 1, 0, 0)
	if twice.ScopeFingerprint == "" || twice.ScopeFingerprint != baseline.ScopeFingerprint {
		t.Fatal("scan completions changed the approved scope fingerprint")
	}
	narrower := accountPath + "&scope_fingerprint=true&repeat_since=" + first.AsOf.UTC().Format(time.RFC3339Nano)
	assertInventoryRepeat(t, handler, narrower, first.AsOf, 0, 1, 0)
	allScopes := freshnessPath + "?limit=1&state=stale&scope_fingerprint=true&repeat_since=" + stamp
	if report := assertInventoryRepeat(t, handler, allScopes, since, 1, 0, 2); len(report.Items) != 0 {
		t.Fatalf("detail filter was lost from repeat report: %+v", report.Items)
	}
	checkInventoryRepeatCLI(t, server, stamp, true)

	stale := startFreshnessScan(t, store, key)
	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=2 WHERE (tenant_id,account_id)=('lab','tc')`)
	if _, _, err := store.ScanPage(t.Context(), stale, freshnessDiscovery{}); !errors.Is(err, inventory.ErrStale) {
		t.Fatalf("previous credential still authorizes the old scan: %v", err)
	}
	assertInventoryRepeat(t, handler, repeatPath, since, 0, 0, 1)
	finishFreshnessScan(t, store, startFreshnessScan(t, store, key))
	assertInventoryRepeat(t, handler, repeatPath, since, 0, 1, 0)
	finishFreshnessScan(t, store, startFreshnessScan(t, store, key))
	assertInventoryRepeat(t, handler, repeatPath, since, 1, 0, 0)
}

func assertInventoryRepeat(t *testing.T, handler http.Handler, path string, since time.Time, twice, once, pending int64) inventory.FreshnessReport {
	t.Helper()
	report := getFreshnessReport(t, handler, path)
	got := report.RepeatSummary
	if got == nil || !got.Since.Equal(since) || got.CompletedTwice != twice || got.CompletedOnce != once || got.Pending != pending ||
		report.Summary.Total != twice+once+pending {
		t.Fatalf("unexpected repeat report: got %+v, want twice=%d once=%d pending=%d since=%s", got, twice, once, pending, since)
	}
	return report
}

func checkInventoryRepeatCLI(t *testing.T, server *httptest.Server, since string, wantPass bool) {
	t.Helper()
	var out bytes.Buffer
	args := []string{"inventory-sample", "lab", "compute", "--provider", "tencent-cvm", "--account", "tc",
		"--scope-manifest", "--samples", "1", "--repeat-since", since}
	err := commands.RunGovernanceClient(t.Context(), args, server.URL, freshnessToken, strings.NewReader(fixtureScopeManifest),
		&out, server.Client().Transport)
	decoder := json.NewDecoder(&out)
	var sample commands.InventorySample
	var summary commands.InventorySampleResult
	readErr := errors.Join(decoder.Decode(&sample), decoder.Decode(&summary))
	if (err == nil) != wantPass || readErr != nil || sample.RepeatSummary == nil || !sample.Passed ||
		summary.Passed != 1 || summary.ThresholdMet != wantPass || summary.RepeatThresholdMet == nil ||
		*summary.RepeatThresholdMet != wantPass {
		t.Fatalf("repeat CLI: sample=%+v summary=%+v run=%v read=%v", sample, summary, err, readErr)
	}
}
