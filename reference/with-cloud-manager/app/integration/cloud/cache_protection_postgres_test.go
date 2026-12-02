package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/inventory"
)

const cacheProtectionFixturePath = "/v1/tenants/lab/projects/compute/governance/cache-protection"

func TestAcceptanceCacheProtectionReport(t *testing.T) {
	db, app := prepareFreshnessReport(t)
	seedCacheProtection(t, db)
	path := cacheProtectionFixturePath
	want := inventory.CacheProtectionSummary{Total: 8, InventoryUnavailable: 1, RefreshFailed: 1,
		Backups: inventory.ProtectionCounts{Ready: 2, Outdated: 1, Missing: 2, Stale: 1, Unsupported: 1, Unobserved: 1}}
	var items = make(map[string]inventory.CacheProtectionItem)
	for cursor := ""; ; {
		params := url.Values{"limit": {"2"}}
		if cursor != "" {
			params.Set("after", cursor)
		}
		page := readCacheProtection(t, app, path+"?"+params.Encode())
		if page.Summary != want || len(page.Items) != 2 || page.Window != 86400 || page.MaxAge != 86400 {
			t.Fatalf("unexpected coverage page: %+v", page)
		}
		for _, item := range page.Items {
			if _, exists := items[item.ID]; exists {
				t.Fatalf("cache %s was returned twice", item.ID)
			}
			items[item.ID] = item
		}
		cursor = page.Next
		if cursor == "" {
			break
		}
	}
	if len(items) != 8 || items["hw-stopped"].Backups.Status != "missing" || items["tc-node"].Backups.Status != "missing" ||
		items["tc-stale"].Backups.Status != "stale" || items["tc-stale"].Backups.LatestEvidenceAt != nil ||
		items["tc-ready"].Backups.Status != "ready" || items["tc-ready"].Backups.LatestEvidenceAt == nil ||
		items["ali-legacy"].Backups.Status != "ready" || items["cache-paused"].Backups.ObservedAt != nil {
		t.Fatalf("failed to apply backup scope, expiry, freshness or inventory rules: %+v", items)
	}
	if age := time.Since(*items["tc-ready"].Backups.LatestEvidenceAt); age < 2*time.Hour || age > 3*time.Hour {
		t.Fatalf("expired projection did not fall back to the older unexpired backup: %v", age)
	}
	if got := readCacheProtection(t, app, path+"?finding=refresh_failed"); got.Summary != want || len(got.Items) != 1 || got.Items[0].ID != "ali-old" {
		t.Fatalf("incorrect refresh failure coverage: %+v", got)
	}
	if got := readCacheProtection(t, app, path+"?account=ali&max_age_seconds=259200"); got.Summary.Backups.Ready != 2 || got.Summary.Total != 2 {
		t.Fatalf("backup age threshold was ignored: %+v", got)
	}
	if got := readCacheProtection(t, app, strings.Replace(path, "/compute/", "/shared/", 1)); got.Summary.Total != 4 || got.Summary.RefreshFailed != 0 {
		t.Fatalf("shared read exposed project schedule metadata: %+v", got)
	}
	for _, invalid := range []string{"?finding=recovery_attention", "?account=tc&after=ali%2Fcn-hangzhou%2Fali-old", "?window_seconds=59&limit=1"} {
		requireFreshnessStatus(t, freshnessRequest(t, app, path+invalid, freshnessToken), http.StatusBadRequest)
	}
	requireFreshnessStatus(t, freshnessRequest(t, app, strings.Replace(path, "/lab/", "/foreign/", 1), freshnessToken), http.StatusForbidden)
	checkCacheProtectionCLI(t, app)

	execFreshness(t, db, `UPDATE cmp_cache_backups SET coverage_refresh_started_at=refresh_started_at,
		coverage_ready_at=now()-interval '1 hour' WHERE external_id='ali-legacy';
		UPDATE cmp_cache_backups SET refresh_started_at=clock_timestamp(),observed_at=clock_timestamp(),backups='[]'
		WHERE external_id='ali-legacy'`)
	got := readCacheProtection(t, app, path+"?account=ali&finding=backup_attention")
	if got.Summary.Backups.Missing != 1 || len(got.Items) != 2 || got.Items[0].ID != "ali-legacy" ||
		got.Items[0].Backups.LatestEvidenceAt != nil {
		t.Fatalf("a legacy refresh kept the previous coverage projection authoritative: %+v", got)
	}
}

func readCacheProtection(t *testing.T, app http.Handler, path string) inventory.CacheProtectionReport {
	t.Helper()
	response := freshnessRequest(t, app, path, freshnessToken)
	requireFreshnessStatus(t, response, http.StatusOK)
	var report inventory.CacheProtectionReport
	testsupport.DecodeProjectData(t, response, &report)
	if response.Header().Get("Cache-Control") != "no-store" || report.Items == nil || report.AsOf.IsZero() ||
		strings.Contains(response.Body.String(), "fixture/private") {
		t.Fatal("coverage report exposed restricted data or lacked snapshot metadata")
	}
	return report
}

func checkCacheProtectionCLI(t *testing.T, app http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	err := commands.RunGovernanceClient(t.Context(), []string{"cache-protection", "lab", "compute", "--account", "hw", "--finding", "backup_attention"},
		server.URL, freshnessToken, nil, &output, server.Client().Transport)
	var report inventory.CacheProtectionReport
	if err != nil || json.Unmarshal(output.Bytes(), &report) != nil || report.Summary.Backups.Missing != 1 ||
		len(report.Items) != 1 || report.Items[0].ID != "hw-stopped" {
		t.Fatalf("cache protection CLI did not use the same report: %v", err)
	}
	response := freshnessRequest(t, app, "/openapi.json", freshnessToken)
	requireFreshnessStatus(t, response, http.StatusOK)
	if !strings.Contains(response.Body.String(), `"listCacheProtection"`) {
		t.Fatal("coverage endpoint missing from strict OpenAPI")
	}
}

func seedCacheProtection(t *testing.T, db *sql.DB) {
	t.Helper()
	execFreshness(t, db, `
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until,running)
		SELECT tenant_id,account_id,CASE account_id WHEN 'ali' THEN 'cn-hangzhou' WHEN 'hw' THEN 'cn-north-4'
			ELSE 'ap-guangzhou' END,'cache-instance',1,now(),false FROM cmp_cloud_accounts;
		WITH fixtures(tenant,account,id,engine,product) AS (VALUES
			('lab','tc','tc-ready','redis','tencent-redis'),('lab','tc','tc-node','redis','tencent-redis'),
			('lab','tc','tc-stale','redis','tencent-redis'),('lab','tc','tc-mem','memcached','tencent-redis'),
			('lab','ali','ali-old','redis','alibaba-tair'),('lab','ali','ali-legacy','redis','alibaba-tair'),
			('lab','hw','hw-stopped','redis','huawei-dcs'),('lab','paused','cache-paused','redis','tencent-redis'),
			('foreign','tc','tc-node','redis','tencent-redis'))
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,cache_instance)
		SELECT s.scope_id,f.id,f.id,'available',1,jsonb_build_object('product',f.product,'engine',f.engine)
		FROM fixtures f JOIN cmp_inventory_scopes s ON (s.tenant_id,s.account_id)=(f.tenant,f.account) AND s.kind='cache-instance';
		INSERT INTO cmp_cache_backups(scope_id,external_id,product,credential_revision,refresh_started_at,observed_at,window_start,window_end,backups,
			coverage_refresh_started_at,coverage_ready_at,coverage_expires_at)
		SELECT o.scope_id,o.external_id,o.cache_instance->>'product',1,now()-interval '10 minutes',
			CASE WHEN external_id='tc-stale' THEN now()-interval '2 days' ELSE now()-interval '10 minutes' END,
			now()-interval '30 days',now()-interval '10 minutes',
			CASE external_id
			WHEN 'tc-ready' THEN jsonb_build_array(
				jsonb_build_object('status','ready','scope','instance','started_at',now()-interval '1 hour','expires_at',now()-interval '1 minute'),
				jsonb_build_object('status','ready','scope','instance','started_at',now()-interval '2 hours','expires_at',now()+interval '1 hour'))
			WHEN 'tc-node' THEN jsonb_build_array(jsonb_build_object('status','ready','scope','node','started_at',now()-interval '1 hour'))
			WHEN 'hw-stopped' THEN jsonb_build_array(jsonb_build_object('status','ready','scope','instance','restorable',false,'started_at',now()-interval '1 hour'))
			WHEN 'ali-old' THEN jsonb_build_array(jsonb_build_object('status','ready','scope','cluster','started_at',now()-interval '2 days'))
			ELSE jsonb_build_array(jsonb_build_object('status','ready','scope','cluster','started_at',now()-interval '1 hour')) END,
			CASE WHEN external_id='tc-ready' THEN now()-interval '10 minutes' END,
			CASE WHEN external_id='tc-ready' THEN now()-interval '1 hour' END,
			CASE WHEN external_id='tc-ready' THEN now()-interval '1 minute' END
		FROM cmp_inventory_objects o JOIN cmp_inventory_scopes s USING(scope_id) WHERE s.kind='cache-instance' AND o.external_id<>'tc-mem';
		INSERT INTO cmp_inventory_schedules(tenant_id,account_id,region,kind,target_id,interval_seconds,enabled,
			last_outcome,last_finished_at,last_verified_failure_at,last_verified_failure_revision)
		VALUES ('lab','tc','ap-guangzhou','cache-backups','tc-node',600,true,NULL,NULL,NULL,NULL),
		       ('lab','ali','cn-hangzhou','cache-backups','ali-old',600,true,'throttled',now(),now(),1),
		       ('lab','hw','cn-north-4','cache-backups','hw-stopped',600,true,NULL,NULL,NULL,NULL),
		       ('foreign','tc','ap-guangzhou','cache-backups','tc-node',600,true,NULL,NULL,NULL,NULL)`)
}
