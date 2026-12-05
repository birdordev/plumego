package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceReleaseDispatchPeerClaimPolicy(t *testing.T) {
	raw := []byte(`{
		"require_peer_claim_overlap":true,
		"require_controller_revision":true,
		"cohorts":[
			{"tenant":"primary","provider":"tencent-cvm","minimum_claims":1,"maximum_p95_ms":40},
			{"tenant":"quiet","provider":"tencent-cvm","minimum_claims":1,"maximum_p95_ms":40}
		]
	}`)
	var dispatch releaseDispatchPolicy
	if !models.DecodeUniqueJSONObject(raw, &dispatch, true) || !dispatch.valid() {
		t.Fatal("应接受带候选控制器版本的低流量租户同窗领取策略")
	}
	start := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	policy := releaseCapacityPolicy{From: start, Until: start.Add(time.Second), InventoryDispatch: &dispatch,
		AssetWorkloadSHA256: strings.Repeat("1", 64), AdmissionWorkloadSHA256: strings.Repeat("2", 64),
		RequireWorkloadAPIRevision: true, RequireExportPressure: true}
	if !policy.valid(start, start.Add(time.Minute)) {
		t.Fatal("应接受已配置双租户导出证据的容量策略")
	}
	policy.RequireExportPressure = false
	if policy.valid(start, start.Add(time.Minute)) {
		t.Fatal("缺少双租户导出时不应接受同窗领取策略")
	}
	dispatch.RequireControllerRevision = false
	if dispatch.valid() {
		t.Fatal("缺少控制器版本约束时不应接受同窗领取策略")
	}
}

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
			result := verifyReleaseDispatch(t.Context(), releaseArchive{root: root}, window, files, AssetCapacityManifest{Inventory: workload}, "primary", "", nil, nil)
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

func TestReleaseDispatchRequiresPublicationDuringEverySuccessfulExport(t *testing.T) {
	from := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	revision := strings.Repeat("b", 40)
	scope := inventory.FreshnessScopeKey{Provider: provider.AlibabaECS, Account: "acct", Region: "cn-test", Kind: "instance"}
	for _, tc := range []struct {
		name       string
		alter      func(*releaseInventoryScanLog)
		appendLog  func(releaseInventoryScanLog) any
		noExport   bool
		invalidate string
	}{
		{name: "matching committed publications"},
		{name: "identical collection duplicate", appendLog: func(log releaseInventoryScanLog) any { return log }},
		{name: "observation exactly at export end", invalidate: "inventory_dispatch_export_overlap_unverified",
			alter: func(log *releaseInventoryScanLog) { log.Scan.ObservedAt = from.Add(200 * time.Millisecond) }},
		{name: "write already completed before export", invalidate: "inventory_dispatch_export_overlap_unverified",
			alter: func(log *releaseInventoryScanLog) { log.Scan.Publication.CompletedAt = from.Add(99 * time.Millisecond) }},
		{name: "no matching schedule fence", invalidate: "inventory_dispatch_export_overlap_unverified",
			alter: func(log *releaseInventoryScanLog) { log.Scan.Publication.ScheduleFence = 20 }},
		{name: "older controller build", invalidate: "inventory_dispatch_export_overlap_unverified",
			alter: func(log *releaseInventoryScanLog) { log.Revision = strings.Repeat("c", 40) }},
		{name: "legacy publication log", invalidate: "inventory_dispatch_export_overlap_unverified",
			alter: func(log *releaseInventoryScanLog) { log.Scan.Publication = nil }},
		{name: "foreign tenant publication", invalidate: "inventory_dispatch_export_overlap_unverified",
			alter: func(log *releaseInventoryScanLog) { log.Scan.Tenant = "outside" }},
		{name: "different credential generation", invalidate: "inventory_dispatch_publication_log_invalid",
			alter: func(log *releaseInventoryScanLog) { log.Scan.CredentialRevision++ }},
		{name: "write predates its claim", invalidate: "inventory_dispatch_publication_log_invalid",
			alter: func(log *releaseInventoryScanLog) { log.Scan.Publication.CompletedAt = from.Add(3 * time.Millisecond) }},
		{name: "publication observed before the write", invalidate: "inventory_dispatch_publication_log_invalid",
			alter: func(log *releaseInventoryScanLog) {
				log.Scan.ObservedAt = log.Scan.Publication.CompletedAt.Add(-time.Millisecond)
			}},
		{name: "conflicting duplicates", invalidate: "inventory_dispatch_publication_log_invalid",
			appendLog: func(log releaseInventoryScanLog) any { log.Scan.Fence++; return log }},
		{name: "failed attempt only", invalidate: "inventory_dispatch_export_overlap_unverified", noExport: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var archive bytes.Buffer
			write := func(event any) {
				t.Helper()
				if err := json.NewEncoder(&archive).Encode(event); err != nil {
					t.Fatal(err)
				}
			}
			write(map[string]any{"msg": "unrelated", "scan": "ignored by publication proof"})
			binding := inventory.FreshnessScopeBinding{FreshnessScopeKey: scope, ScheduleID: 13, CredentialRevision: 5, ActivatedAt: from.Add(-time.Minute)}
			for i, at := range []time.Duration{120 * time.Millisecond, 350 * time.Millisecond} {
				fence := int64(i + 4)
				write(map[string]any{"msg": controller.InventoryDispatchEvent, "schema_version": 1, "controller_revision": revision,
					"tenant": "primary", "provider": scope.Provider, "account": scope.Account, "region": scope.Region, "kind": scope.Kind,
					"schedule_id": binding.ScheduleID, "fence": fence, "credential_revision": binding.CredentialRevision,
					"schedule_activated_at": binding.ActivatedAt, "due_at": from, "claimed_at": from.Add(5 * time.Millisecond), "due_wait_ms": 5})
				log := releaseInventoryScanLog{Message: inventory.InventoryScanObservationEvent, SchemaVersion: 1, Revision: revision,
					Scan: inventory.ScanObservation{Tenant: "primary", Provider: scope.Provider, Account: scope.Account,
						Region: scope.Region, Kind: provider.Instance, ScopeID: 9, Fence: fence + 100, Generation: fence, CredentialRevision: binding.CredentialRevision,
						Outcome: inventory.ScanCompleted, ObservedAt: from.Add(at + 10*time.Millisecond),
						Publication: &inventory.ScanPublication{CompletedAt: from.Add(at), ScheduleID: binding.ScheduleID, ScheduleFence: fence}}}
				if i == 0 && tc.alter != nil {
					tc.alter(&log)
				}
				write(log)
				if i == 0 && tc.appendLog != nil {
					write(tc.appendLog(log))
				}
			}
			digest, err := inventory.FreshnessScopeBindingFingerprint([]inventory.FreshnessScopeBinding{binding})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			writeReleaseFixture(t, dir, "controller.ndjson", archive.Bytes())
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
				RequireScopeCoverage: true, RequireScopeBinding: true, RequireControllerRevision: true, RequireExportOverlap: true,
				Cohorts: []releaseDispatchCohort{
					{DispatchCohort: DispatchCohort{Tenant: "primary", Provider: scope.Provider}, MinimumClaims: 2, MaximumP95MS: new(int64(10))},
				},
			}}
			exports := &assetCapacityExportEvidence{ThresholdMet: true, Attempts: []assetCapacityExportAttempt{
				{Name: "csv", Status: http.StatusOK, StartedAt: from.Add(100 * time.Millisecond), FinishedAt: from.Add(200 * time.Millisecond)},
				{Name: "busy", Status: http.StatusTooManyRequests, StartedAt: from, FinishedAt: from.Add(time.Millisecond)},
				{Name: "cmdb", Status: http.StatusOK, StartedAt: from.Add(300 * time.Millisecond), FinishedAt: from.Add(500 * time.Millisecond)},
			}}
			if tc.noExport {
				exports.Attempts = exports.Attempts[1:2]
			}
			workload := &AssetCapacityInventoryManifest{Scopes: []inventory.FreshnessScopeKey{scope}}
			files := releaseArtifact{Path: "controller.ndjson", SHA256: releaseSHA256(archive.Bytes())}
			result := verifyReleaseDispatch(t.Context(), releaseArchive{root: root}, window, files, AssetCapacityManifest{Inventory: workload}, "primary", revision,
				map[string]string{scope.Provider: digest}, exports)
			if result.ExportOverlap == nil || result.Passed != (tc.invalidate == "") || result.Issue != tc.invalidate {
				t.Fatalf("unexpected overlap verification: %+v (%+v)", result, result.ExportOverlap)
			}
			if tc.invalidate == "" && (len(result.ExportOverlap.Exports) != 2 || result.ExportOverlap.Exports[0].Publications != 1 ||
				result.ExportOverlap.Exports[1].Publications != 1) {
				t.Fatalf("duplicates or failed downloads inflated evidence: %+v", result.ExportOverlap.Exports)
			}
		})
	}
}

func TestAcceptanceReleaseDispatchMeasuresPeerClaimsDuringExportPressure(t *testing.T) {
	from := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
	at := func(ms int) time.Time { return from.Add(time.Duration(ms) * time.Millisecond) }
	revision := strings.Repeat("a", 40)
	workload := AssetCapacityManifest{
		Inventory: &AssetCapacityInventoryManifest{Scopes: []inventory.FreshnessScopeKey{{
			Provider: provider.TencentCVM, Account: "hot", Region: "ap-test", Kind: "instance",
		}}},
		ExportPressure: &assetCapacityExportManifest{PeerTenant: "quiet", Peer: assetCapacityExportScope{AllowedAccounts: []string{"cold"}},
			Cases: []assetCapacityExportCase{
				{Actor: exportPrimary, Format: exportCSV}, {Actor: exportPeer, Format: exportCSV},
				{Actor: exportPrimary, Format: exportCMDB}, {Actor: exportPeer, Format: exportCMDB}, {Actor: exportPeer, Format: exportCMDB},
			}},
	}
	exports := &assetCapacityExportEvidence{ThresholdMet: true, Attempts: []assetCapacityExportAttempt{
		{Status: http.StatusOK, StartedAt: at(100), FinishedAt: at(450)},
		{Status: http.StatusOK, StartedAt: at(200), FinishedAt: at(400)},
		{Status: http.StatusOK, StartedAt: at(350), FinishedAt: at(570)},
		{Status: http.StatusOK, StartedAt: at(360), FinishedAt: at(550)},
		{Status: http.StatusTooManyRequests, StartedAt: at(365), FinishedAt: at(565)},
	}}
	for _, tc := range []struct {
		name              string
		first, second     int
		wait, claims, p95 int
		issue             string
		omitPeerCohort    bool
	}{
		{name: "left boundary and simultaneous formats", first: 200, second: 390, wait: 24, claims: 2, p95: 24},
		{name: "right boundary and throttled export excluded", first: 550, second: 560, wait: 5, issue: "inventory_dispatch_peer_overlap_minimum_claims_not_met"},
		{name: "window-wide p95 hides slow overlap", first: 200, second: 390, wait: 80, claims: 2, p95: 80, issue: "inventory_dispatch_peer_overlap_maximum_p95_exceeded"},
		{name: "export tenant missing from approved cohorts", omitPeerCohort: true, issue: "inventory_dispatch_peer_cohort_missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log bytes.Buffer
			id := 0
			claim := func(tenant, account string, claimed, wait int) {
				t.Helper()
				id++
				event := map[string]any{"msg": controller.InventoryDispatchEvent, "schema_version": 1,
					"tenant": tenant, "account": account, "provider": provider.TencentCVM, "kind": "instance", "region": "ap-test",
					"schedule_id": id, "fence": 1, "controller_revision": revision,
					"due_at": at(claimed - wait), "claimed_at": at(claimed), "due_wait_ms": wait}
				if err := json.NewEncoder(&log).Encode(event); err != nil {
					t.Fatal(err)
				}
			}
			claim("primary", "hot", 375, 7)
			claim("quiet", "outside-export", 375, 6)
			claim("quiet", "cold", 550, 8)
			if !tc.omitPeerCohort {
				claim("quiet", "cold", tc.first, tc.wait)
				claim("quiet", "cold", tc.second, 13)
			}
			for i := range 20 {
				claim("quiet", "cold", 600+i, 5)
			}
			dir := t.TempDir()
			writeReleaseFixture(t, dir, "dispatch.ndjson", log.Bytes())
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := root.Close(); err != nil {
					t.Error(err)
				}
			})
			limit := int64(40)
			cohorts := []releaseDispatchCohort{
				{DispatchCohort: DispatchCohort{Tenant: "primary", Provider: provider.TencentCVM}, MinimumClaims: 1, MaximumP95MS: &limit},
			}
			if !tc.omitPeerCohort {
				cohorts = append(cohorts, releaseDispatchCohort{DispatchCohort: DispatchCohort{Tenant: "quiet", Provider: provider.TencentCVM}, MinimumClaims: 2, MaximumP95MS: &limit})
			}
			window := releaseCapacityPolicy{From: from, Until: at(1000), InventoryDispatch: &releaseDispatchPolicy{
				Cohorts: cohorts, RequireControllerRevision: true, RequirePeerClaimOverlap: true,
			}}
			artifact := releaseArtifact{Path: "dispatch.ndjson", SHA256: releaseSHA256(log.Bytes())}
			result := verifyReleaseDispatch(t.Context(), releaseArchive{root: root}, window, artifact, workload, "primary", revision, nil, exports)
			if result.Passed != (tc.issue == "") {
				t.Fatalf("同窗领取核验结果不符: %+v", result)
			}
			if tc.omitPeerCohort {
				if result.Issue != tc.issue {
					t.Fatalf("应指出缺少获批的低流量租户: %+v", result)
				}
				return
			}
			if len(result.Cohorts) != 2 || result.Cohorts[0].ExportOverlapClaims != nil {
				t.Fatalf("只应对导出对照租户统计同窗领取: %+v", result.Cohorts)
			}
			peer := result.Cohorts[1]
			if peer.Observed.Claims != 24 || peer.Observed.P95 > limit || peer.ExportOverlapClaims == nil ||
				peer.ExportOverlapClaims.Claims != tc.claims || peer.ExportOverlapClaims.P95 != int64(tc.p95) || strings.Join(peer.Issues, ",") != tc.issue {
				t.Fatalf("全窗口或同窗领取证据不符: %+v, 同窗统计 %+v", peer, peer.ExportOverlapClaims)
			}
		})
	}
}

func TestCapacityExportOverlapRequiresPinnedScopeAndExports(t *testing.T) {
	from := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, change := range []struct {
		name string
		edit func(*releaseCapacityPolicy)
	}{
		{"export evidence disabled", func(p *releaseCapacityPolicy) { p.RequireExportPressure = false }},
		{"controller revision disabled", func(p *releaseCapacityPolicy) { p.InventoryDispatch.RequireControllerRevision = false }},
		{"scope binding disabled", func(p *releaseCapacityPolicy) { p.InventoryDispatch.RequireScopeBinding = false }},
		{"continuity disabled", func(p *releaseCapacityPolicy) { p.RequireInventoryContinuity = false }},
	} {
		t.Run(change.name, func(t *testing.T) {
			policy := releaseCapacityPolicy{From: from, Until: from.Add(time.Second),
				AssetWorkloadSHA256: strings.Repeat("1", 64), AdmissionWorkloadSHA256: strings.Repeat("2", 64),
				RequireExportPressure: true, RequireInventoryContinuity: true, RequireWorkloadAPIRevision: true,
				InventoryDispatch: &releaseDispatchPolicy{
					RequireScopeCoverage: true, RequireScopeBinding: true, RequireControllerRevision: true, RequireExportOverlap: true,
					Cohorts: []releaseDispatchCohort{
						{DispatchCohort: DispatchCohort{Tenant: "main", Provider: provider.HuaweiECS}, MinimumClaims: 1, MaximumP95MS: new(int64(10))},
					},
				},
			}
			if !policy.valid(from, from.Add(time.Minute)) {
				t.Fatal("valid overlap policy rejected")
			}
			change.edit(&policy)
			if policy.valid(from, from.Add(time.Minute)) {
				t.Fatal("incomplete overlap policy accepted")
			}
		})
	}
}
