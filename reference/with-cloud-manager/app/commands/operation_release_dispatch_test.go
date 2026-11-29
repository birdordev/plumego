package commands

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestReleaseDispatchCoverageBindsExactScopes(t *testing.T) {
	from := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	approved := inventory.FreshnessScopeKey{Provider: provider.TencentCVM, Account: "approved", Region: "ap-test", Kind: "instance"}
	global := inventory.FreshnessScopeKey{Provider: provider.TencentCVM, Account: "approved", Region: "", Kind: "dns-zone"}
	workload := &AssetCapacityInventoryManifest{Scopes: []inventory.FreshnessScopeKey{approved, global}}
	maxWait := int64(20)
	for _, tc := range []struct {
		name         string
		missingField bool
		strict       bool
		claims       int
		missing      []inventory.FreshnessScopeKey
	}{
		{name: "explicit global region", strict: true, claims: 3},
		{name: "omitted region cannot prove global scope even with enough claims", strict: true, missingField: true, claims: 2, missing: []inventory.FreshnessScopeKey{global}},
		{name: "legacy aggregate can still use logs without region", missingField: true, claims: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log bytes.Buffer
			nextID := 0
			write := func(key inventory.FreshnessScopeKey, tenant string, omitRegion bool) {
				t.Helper()
				nextID++
				event := map[string]any{"msg": controller.InventoryDispatchEvent, "schema_version": 1,
					"tenant": tenant, "account": key.Account, "provider": key.Provider, "kind": key.Kind, "schedule_id": nextID,
					"fence": 1, "due_at": from, "claimed_at": from.Add(10 * time.Millisecond), "due_wait_ms": 10}
				if !omitRegion {
					event["region"] = key.Region
				}
				if err := json.NewEncoder(&log).Encode(event); err != nil {
					t.Fatal(err)
				}
			}
			write(approved, "primary", false)
			write(approved, "primary", false)
			write(global, "primary", tc.missingField)
			other := approved
			other.Account = "outside-project"
			write(other, "primary", false)
			other = approved
			other.Region = "ap-other"
			write(other, "primary", false)
			other = approved
			other.Kind = "volume"
			write(other, "primary", false)
			write(other, "quiet", true)
			dir := t.TempDir()
			writeReleaseFixture(t, dir, "scoped.ndjson", log.Bytes())
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := root.Close(); err != nil {
					t.Error(err)
				}
			})
			window := releaseCapacityPolicy{From: from, Until: from.Add(time.Second), InventoryDispatch: &releaseDispatchPolicy{
				RequireScopeCoverage: tc.strict, Cohorts: []releaseDispatchCohort{
					{DispatchCohort: DispatchCohort{Tenant: "primary", Provider: approved.Provider}, MinimumClaims: 2, MaximumP95MS: &maxWait},
					{DispatchCohort: DispatchCohort{Tenant: "quiet", Provider: approved.Provider}, MinimumClaims: 1, MaximumP95MS: &maxWait},
				},
			}}
			files := releaseArtifact{Path: "scoped.ndjson", SHA256: releaseSHA256(log.Bytes())}
			result := verifyReleaseDispatch(t.Context(), releaseArchive{root: root}, window, files, workload, "primary", "", nil)
			if result.Passed != (len(tc.missing) == 0) || len(result.Cohorts) != 2 {
				t.Fatalf("unexpected dispatch result: %+v", result)
			}
			primary, quiet := result.Cohorts[0], result.Cohorts[1]
			if primary.Observed.Claims != tc.claims || quiet.Observed.Claims != 1 || quiet.ScopeCoverage != nil ||
				(primary.ScopeCoverage != nil) != tc.strict {
				t.Fatalf("unexpected cohort counts: %+v", result.Cohorts)
			}
			if coverage := primary.ScopeCoverage; coverage != nil && (coverage.Expected != 2 || coverage.Covered != 2-len(tc.missing) ||
				!slices.Equal(coverage.Missing, tc.missing)) {
				t.Fatalf("unexpected scope coverage: %+v", coverage)
			}
		})
	}
}
