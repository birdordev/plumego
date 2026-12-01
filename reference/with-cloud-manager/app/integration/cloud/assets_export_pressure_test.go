package cloudtest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"
)

const exportPressureToken = "fixture-capacity-concurrent-export-reader"

func TestCapacityProjectAssetsWithExportPressure(t *testing.T) {
	requireAssetCapacity(t)
	first, cases, db := startAssetCapacity(t)
	seedAssetCapacityIsolation(t, db)
	seedExportPressureTenant(t, db)
	second := snapshotExportReplica(t, db)
	cases = append(cases,
		assetCapacityCase{name: "shared", query: "&account=account-48", count: 50, wantAccount: "account-48"},
		assetCapacityCase{name: "private", query: "&account=account-49"},
	)
	for _, sample := range cases {
		if err := readCapacityAssets(t.Context(), first.Client(), first.URL, sample); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("baseline", func(t *testing.T) {
		runAssetCapacityRate(t, first, cases, time.Now().Add(time.Second))
	})
	t.Run("mixed", func(t *testing.T) {
		start := time.Now().Add(time.Second)
		end := start.Add(assetCapacityWindow)
		ctx, cancel := context.WithDeadline(t.Context(), end)
		defer cancel()
		hotReports := make(chan exportPressureReport, 4)
		for _, replica := range []*httptest.Server{first, second} {
			for _, path := range []string{largeCSVExport, cmdbSnapshotExport} {
				go func() {
					work := snapshotPressureRequest{root: "/v1/tenants/exports/projects/heavy", path: path, token: exportPressureToken,
						rows: 100_000, heavy: true}
					hotReports <- driveExportPressure(ctx, replica, start, work)
				}()
			}
		}
		quietReports := make(chan []snapshotPressureResult, 1)
		go func() {
			quietReports <- measureQuietExports(ctx, second, start)
		}()
		runAssetCapacityRate(t, first, cases, start)
		var reports []exportPressureReport
		for range cap(hotReports) {
			reports = append(reports, <-hotReports)
		}
		checkExportPressure(t, start, end, reports, <-quietReports)
	})
}

type exportPressureReport struct {
	path                   string
	completed              []snapshotPressureResult
	throttled, interrupted int
	err                    error
}

func driveExportPressure(ctx context.Context, server *httptest.Server, start time.Time, request snapshotPressureRequest) exportPressureReport {
	report := exportPressureReport{path: request.path}
	if !waitForExportStart(ctx, start) {
		return report
	}
	for ctx.Err() == nil {
		result, err := request.run(ctx, server)
		switch {
		case err != nil && ctx.Err() != nil:
			report.interrupted++
		case err != nil:
			report.err = err
			return report
		case result.throttled:
			report.throttled++
		default:
			report.completed = append(report.completed, result)
		}
		if !waitForExportStart(ctx, time.Now().Add(250*time.Millisecond)) {
			break
		}
	}
	return report
}

func measureQuietExports(ctx context.Context, server *httptest.Server, start time.Time) []snapshotPressureResult {
	results := make([]snapshotPressureResult, 0, 2)
	for i, path := range []string{largeCSVExport, cmdbSnapshotExport} {
		if !waitForExportStart(ctx, start.Add(time.Duration(5+i*10)*time.Second)) {
			break
		}
		request := snapshotPressureRequest{root: "/v1/tenants/bench/projects/ops", path: path, token: assetCapacityToken, rows: 98_000}
		result, err := request.run(ctx, server)
		result.err = err
		results = append(results, result)
	}
	return results
}

func waitForExportStart(ctx context.Context, at time.Time) bool {
	timer := time.NewTimer(time.Until(at))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

func checkExportPressure(t *testing.T, start, end time.Time, hot []exportPressureReport, quiet []snapshotPressureResult) {
	t.Helper()
	completed := make(map[string]int)
	throttled, interrupted := 0, 0
	for _, driver := range hot {
		if driver.err != nil {
			t.Errorf("hot export %s: %v", driver.path, driver.err)
		}
		for _, sample := range driver.completed {
			if sample.started.Before(start) || sample.finished.After(end) {
				t.Errorf("hot export finished outside the observation window: %+v", sample)
				continue
			}
			completed[driver.path]++
		}
		throttled += driver.throttled
		interrupted += driver.interrupted
	}
	t.Logf("hot exports verified CSV=%d CMDB=%d rejected_429=%d interrupted_at_end=%d", completed[largeCSVExport], completed[cmdbSnapshotExport], throttled, interrupted)
	if completed[largeCSVExport] == 0 || completed[cmdbSnapshotExport] == 0 || throttled == 0 {
		t.Error("mixed load did not exercise complete CSV and CMDB exports and admission contention")
	}
	if len(quiet) != 2 {
		t.Errorf("expected both quiet-tenant exports, got %d", len(quiet))
	}
	for _, sample := range quiet {
		t.Logf("quiet export %s rows=%d latency=%s throttled=%t", sample.path, sample.rows, sample.finished.Sub(sample.started).Round(time.Millisecond), sample.throttled)
		if sample.err != nil || sample.throttled || sample.rows != 98_000 || sample.finished.After(end) {
			t.Errorf("quiet export %s did not complete within the mixed load window: %+v", sample.path, sample)
			continue
		}
		if !overlapsHotExport(hot, sample) {
			t.Errorf("quiet export %s did not overlap a completed hot export", sample.path)
		}
	}
}

func overlapsHotExport(hot []exportPressureReport, quiet snapshotPressureResult) bool {
	for _, driver := range hot {
		for _, sample := range driver.completed {
			if sample.started.Before(quiet.finished) && quiet.started.Before(sample.finished) {
				return true
			}
		}
	}
	return false
}

func seedExportPressureTenant(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_tenants VALUES ('exports');
		INSERT INTO cmp_projects(tenant_id,project_id) VALUES ('exports','heavy');
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject) VALUES ('exports','reader','service','capacity','reader');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('exports','heavy','reader','viewer');
		INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
			SELECT 'exports','export-'||account_id,'heavy',provider,'exports-'||account_id,credential_ref,'read_only'
			FROM cmp_cloud_accounts WHERE tenant_id='bench';
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,running,lease_until,completed_at)
			SELECT 'exports','export-'||account_id,region,kind,1,false,now(),now() FROM cmp_inventory_scopes WHERE tenant_id='bench';
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
			SELECT dst.scope_id,o.external_id,'export tenant '||o.name,o.status,1
			FROM cmp_inventory_scopes AS dst JOIN cmp_inventory_scopes AS src
				ON dst.account_id='export-'||src.account_id AND dst.region=src.region AND dst.kind=src.kind
			JOIN cmp_inventory_objects AS o ON o.scope_id=src.scope_id WHERE dst.tenant_id='exports' AND src.tenant_id='bench';
		ANALYZE cmp_tenants;
		ANALYZE cmp_cloud_accounts;
		ANALYZE cmp_inventory_scopes;
		ANALYZE cmp_inventory_objects;`); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(exportPressureToken))
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'exports','reader',now()+interval '1 hour')`, hash[:]); err != nil {
		t.Fatal(fmt.Errorf("seed hot tenant credential: %w", err))
	}
}
