package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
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

func TestAcceptanceInventoryRepeatRejectsScansStartedBeforeWindow(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	store := inventory.NewStore(db)
	keys := []inventory.Key{
		{Tenant: "lab", Account: "tc", Region: "ap-test", Kind: provider.Instance},
		{Tenant: "lab", Account: "ali", Region: "cn-test", Kind: provider.Instance},
		{Tenant: "lab", Account: "hw", Region: "cn-test", Kind: provider.Instance},
	}
	partials := make([]inventory.Claim, len(keys))
	for i, key := range keys {
		partial, done, err := store.ScanPage(t.Context(), startFreshnessScan(t, store, key), freshnessDiscovery{next: "old-page"})
		if err != nil || done {
			t.Fatalf("could not prepare an earlier scan: done=%t error=%v", done, err)
		}
		partials[i] = partial
	}
	var since time.Time
	if err := db.QueryRowContext(t.Context(), "SELECT clock_timestamp()").Scan(&since); err != nil {
		t.Fatal(err)
	}
	since = since.UTC()
	path := freshnessPath + "?scope_fingerprint=true&repeat_since=" + since.Format(time.RFC3339Nano)
	for i, key := range keys {
		if err := store.Yield(t.Context(), partials[i]); err != nil {
			t.Fatal(err)
		}
		resumed := startFreshnessScan(t, store, key)
		adapter := inventoryRepeatDiscovery(func(cursor string) (provider.Page, error) {
			if cursor != "old-page" {
				t.Fatalf("lease handoff lost its earlier checkpoint: %q", cursor)
			}
			return provider.Page{}, nil
		})
		if _, done, err := store.ScanPage(t.Context(), resumed, adapter); err != nil || !done {
			t.Fatalf("resumed scan did not finish: done=%t error=%v", done, err)
		}
	}
	report := assertInventoryRepeat(t, handler, path, since, 0, 0, 3)
	if report.Summary.Fresh != 3 {
		t.Fatalf("earlier scans should still establish ordinary freshness: %+v", report.Summary)
	}
	for _, key := range keys {
		finishFreshnessScan(t, store, startFreshnessScan(t, store, key))
	}
	assertInventoryRepeat(t, handler, path, since, 0, 3, 0)

	for _, key := range keys {
		partial, done, err := store.ScanPage(t.Context(), startFreshnessScan(t, store, key), freshnessDiscovery{next: "expired-page"})
		if err != nil || done {
			t.Fatalf("could not prepare a cursor restart: done=%t error=%v", done, err)
		}
		expired := inventoryRepeatDiscovery(func(cursor string) (provider.Page, error) {
			if cursor != "expired-page" {
				t.Fatalf("unexpected expiration cursor: %q", cursor)
			}
			return provider.Page{}, &provider.Failure{Kind: provider.ExpiredCursor}
		})
		if _, _, err := store.ScanPage(t.Context(), partial, expired); !provider.IsFailure(err, provider.ExpiredCursor) {
			t.Fatalf("expected expired cursor: %v", err)
		}
	}
	assertInventoryRepeat(t, handler, path, since, 0, 3, 0)
	for _, key := range keys {
		restarted := inventoryRepeatDiscovery(func(cursor string) (provider.Page, error) {
			if cursor != "" {
				t.Fatalf("new generation kept the expired cursor: %q", cursor)
			}
			return provider.Page{}, nil
		})
		if _, done, err := store.ScanPage(t.Context(), startFreshnessScan(t, store, key), restarted); err != nil || !done {
			t.Fatalf("restarted scan did not finish: done=%t error=%v", done, err)
		}
	}
	assertInventoryRepeat(t, handler, path, since, 3, 0, 0)
}

func TestAcceptanceInventoryRepeatRestartsAtScheduleActivation(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	hash := sha256.Sum256([]byte(inventoryAdminToken))
	execFreshness(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('lab','activation-admin','service','fixture','activation-admin');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
		VALUES ('lab','compute','activation-admin','admin')`)
	execFreshness(t, db, `INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','activation-admin',now()+interval '10 minutes')`, hash[:])
	var since time.Time
	if err := db.QueryRowContext(t.Context(), "SELECT clock_timestamp()").Scan(&since); err != nil {
		t.Fatal(err)
	}
	since = since.UTC()
	path := freshnessPath + "?scope_fingerprint=true&repeat_since=" + since.Format(time.RFC3339Nano)
	keys := []inventory.Key{
		{Tenant: "lab", Account: "tc", Region: "ap-test", Kind: provider.Instance},
		{Tenant: "lab", Account: "ali", Region: "cn-test", Kind: provider.Instance},
		{Tenant: "lab", Account: "hw", Region: "cn-test", Kind: provider.Instance},
	}
	store := inventory.NewStore(db)
	for _, key := range keys {
		for range 2 {
			finishFreshnessScan(t, store, startFreshnessScan(t, store, key))
		}
	}
	before := assertInventoryRepeat(t, handler, path, since, 3, 0, 0)
	var partials []inventory.Claim
	for _, key := range keys {
		claim, done, err := store.ScanPage(t.Context(), startFreshnessScan(t, store, key), freshnessDiscovery{next: "previous-plan"})
		if err != nil || done {
			t.Fatalf("could not start scan before schedule activation: %t %v", done, err)
		}
		partials = append(partials, claim)
	}
	for _, key := range keys {
		var id int64
		if err := db.QueryRowContext(t.Context(), `SELECT schedule_id FROM cmp_inventory_schedules
			WHERE (tenant_id,account_id,region,kind)=($1,$2,$3,$4) AND target_id=''`, key.Tenant, key.Account, key.Region, key.Kind).Scan(&id); err != nil {
			t.Fatal(err)
		}
		route := "/v1/tenants/lab/projects/compute/cloud-accounts/" + key.Account + "/inventory-schedules/" + strconv.FormatInt(id, 10)
		scheduleResponse(t, handler, "PATCH", route, inventoryAdminToken, `"1"`, `{"interval_seconds":60,"enabled":false}`, 200)
		scheduleResponse(t, handler, "PATCH", route, inventoryAdminToken, `"2"`, `{"interval_seconds":60,"enabled":true}`, 200)
	}
	after := assertInventoryRepeat(t, handler, path, since, 0, 0, 3)
	if after.ScopeFingerprint != before.ScopeFingerprint || after.ScopeBindingFingerprint == before.ScopeBindingFingerprint || after.Summary.Fresh != 3 {
		t.Fatalf("activation did not preserve ordinary freshness and rebind the evidence: %+v", after)
	}
	for _, partial := range partials {
		finishFreshnessScan(t, store, partial)
	}
	assertInventoryRepeat(t, handler, path, since, 0, 0, 3)
	for _, key := range keys {
		finishFreshnessScan(t, store, startFreshnessScan(t, store, key))
	}
	assertInventoryRepeat(t, handler, path, since, 0, 3, 0)
	for _, key := range keys {
		finishFreshnessScan(t, store, startFreshnessScan(t, store, key))
	}
	assertInventoryRepeat(t, handler, path, since, 3, 0, 0)
}

type inventoryRepeatDiscovery func(string) (provider.Page, error)

func (discover inventoryRepeatDiscovery) Discover(_ context.Context, _ provider.Scope, cursor string) (provider.Page, error) {
	return discover(cursor)
}

func assertInventoryRepeat(t *testing.T, handler http.Handler, path string, since time.Time, twice, once, pending int64) inventory.FreshnessReport {
	t.Helper()
	report := getFreshnessReport(t, handler, path)
	got := report.RepeatSummary
	if got == nil || got.WindowBasis != inventory.FreshnessRepeatWindowBasis || !got.Since.Equal(since) ||
		got.CompletedTwice != twice || got.CompletedOnce != once || got.Pending != pending ||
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
