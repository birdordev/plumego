package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

const cacheBackupActor = "fixture-managed-cache-backup-operator"

func TestAcceptancePublicCloudCacheBackups(t *testing.T) {
	for _, target := range []struct {
		vendor, account, region, product, id, command string
		cluster                                       bool
	}{
		{provider.TencentCVM, "100000000001", "ap-guangzhou", provider.TencentRedis, "crs-fixture", "tencent", false},
		{provider.AlibabaECS, "1000000000000002", "cn-beijing", provider.AlibabaTair, "r-fixture", "alibaba", false},
		{provider.AlibabaECS, "1000000000000002", "cn-beijing", provider.AlibabaTair, "r-fixture", "alibaba", true},
		{provider.HuaweiECS, "1234567890abcdef1234567890abcdef", "cn-north-4", provider.HuaweiDCS, "70000000-0000-4000-8000-000000000019", "huawei", false},
	} {
		label := target.command
		if target.cluster {
			label += "-cluster"
		}
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			f := &cacheBackupFixture{cacheFixture: &cacheFixture{
				vpcCreationFixture: vpcCreationFixture{vendor: target.vendor, account: target.account, region: target.region},
				id:                 target.id, command: target.command, product: target.product,
			}, cluster: target.cluster, at: time.Now().UTC().Truncate(time.Second).Add(-time.Hour)}
			f.observation.Store(3)
			testCacheBackups(t, f)
		})
	}
}

func testCacheBackups(t *testing.T, f *cacheBackupFixture) {
	t.Helper()
	db, api, run, execute := setupCacheBackups(t, f)
	refresh := func() error { return run("refresh-"+f.command+"-cache-backups", "tenant", f.vendor, f.region, f.id) }
	const project = "/v1/tenants/tenant/projects/project/"
	base := project + "assets/caches/" + url.PathEscape(f.id) + "/backups"
	query := url.Values{"account": {f.vendor}, "region": {f.region}, "limit": {"100"}}
	path := base + "?" + query.Encode()
	get := func(path string, status int) *httptest.ResponseRecorder {
		t.Helper()
		res := scheduleResponse(t, api, http.MethodGet, path, cacheBackupActor, "", "", status)
		if res.Header().Get("Cache-Control") != "no-store" || strings.Contains(res.Body.String(), "fixture-restricted-cache-backup") {
			t.Fatal("backup metadata leaked or could be cached")
		}
		return res
	}
	get(path, http.StatusNotFound)
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	var first inventory.CacheBackupPage
	testsupport.DecodeProjectData(t, get(path, http.StatusOK), &first)
	if first.Total != 101 || first.NextOffset != 100 || len(first.Backups) != 100 || first.End.Sub(first.Start) != provider.CacheBackupWindow {
		t.Fatalf("wrong cache backup page: total=%d next=%d size=%d", first.Total, first.NextOffset, len(first.Backups))
	}
	record := first.Backups[0]
	if record.Status != "ready" || !record.StartedAt.Equal(f.at) || (record.Scope == "cluster") != f.cluster ||
		(record.Restorable != nil && *record.Restorable) != (f.cluster || f.vendor == provider.HuaweiECS) ||
		(f.vendor == provider.TencentCVM && record.SizeBytes != nil) {
		t.Fatalf("incorrect vendor metadata: %+v", record)
	}
	var projectionCurrent bool
	var readyAt time.Time
	err := db.QueryRowContext(t.Context(), `SELECT coverage_refresh_started_at=refresh_started_at,coverage_ready_at
		FROM cmp_cache_backups WHERE external_id=$1`, f.id).Scan(&projectionCurrent, &readyAt)
	if err != nil || !projectionCurrent || !readyAt.Equal(record.StartedAt) {
		t.Fatalf("cache refresh did not publish its coverage projection: current=%t ready=%v error=%v", projectionCurrent, readyAt, err)
	}
	get(path+"&offset=100", http.StatusBadRequest)
	stamp := first.ObservedAt.Format(time.RFC3339Nano)
	query.Set("observed_at", stamp)
	query.Set("offset", "100")
	next := base + "?" + query.Encode()
	checkLastCacheBackupPage(t, api, get(next, http.StatusOK), f, stamp)
	get(strings.Replace(path, "/projects/project/", "/projects/other/", 1), http.StatusNotFound)
	get(strings.Replace(path, "/tenants/tenant/", "/tenants/outside/", 1), http.StatusForbidden)

	f.mode.Store(1)
	if err := refresh(); !provider.IsFailure(err, provider.Throttled) {
		t.Fatalf("late-page throttle was not reported: %v", err)
	}
	get(next, http.StatusOK)
	f.mode.Store(2)
	if err := refresh(); !provider.IsFailure(err, provider.InvalidResponse) {
		t.Fatalf("duplicate page was accepted: %v", err)
	}
	get(next, http.StatusOK)

	var stored string
	if err := db.QueryRowContext(t.Context(), "SELECT backups::text FROM cmp_cache_backups").Scan(&stored); err != nil || strings.Contains(stored, "fixture-restricted-cache-backup") {
		t.Fatalf("native restricted fields were persisted: %v", err)
	}
	f.mode.Store(3)
	runCacheBackupSchedule(t, db, api, execute, f)
	get(next, http.StatusConflict)
	var empty inventory.CacheBackupPage
	testsupport.DecodeProjectData(t, get(path, http.StatusOK), &empty)
	if empty.Backups == nil || empty.Total != 0 || !empty.ObservedAt.After(first.ObservedAt) {
		t.Fatalf("no-record response did not replace the previous snapshot: %+v", empty)
	}
	bucketSweepSQL(t, db, "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1")
	bucketSweepSQL(t, db, "UPDATE cmp_inventory_scopes SET credential_revision=credential_revision+1")
	get(path, http.StatusNotFound)
}

func checkLastCacheBackupPage(t *testing.T, api http.Handler, response *httptest.ResponseRecorder, f *cacheBackupFixture, stamp string) {
	t.Helper()
	var last inventory.CacheBackupPage
	testsupport.DecodeProjectData(t, response, &last)
	if len(last.Backups) != 1 || last.NextOffset != 0 {
		t.Fatalf("incorrect last cache backup page: %+v", last)
	}
	local := httptest.NewTLSServer(api)
	defer local.Close()
	var output bytes.Buffer
	args := []string{"cache-backups", "tenant", "project", f.id, "--account", f.vendor, "--region", f.region, "--offset", "100", "--observed-at", stamp}
	err := commands.RunAssetsClient(t.Context(), args, local.URL, cacheBackupActor, &output, local.Client().Transport)
	var cli inventory.CacheBackupPage
	if err != nil || json.Unmarshal(output.Bytes(), &cli) != nil || len(cli.Backups) != 1 || cli.Backups[0].ID != last.Backups[0].ID {
		t.Fatalf("cache backup CLI did not read the same snapshot: %v", err)
	}
}

func setupCacheBackups(t *testing.T, f *cacheBackupFixture) (*sql.DB, http.Handler, func(...string) error, controller.Execute) {
	t.Helper()
	const ref = "fixture/snapshot-delete"
	db := dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region, volume: "fixture-volume", id: "fixture-snapshot",
		class: "standard"}, f.remoteIdentity(), cacheBackupActor, "fixture-managed-cache-backup-reviewer")
	bucketSweepSQL(t, db, "UPDATE cmp_memberships SET role='admin' WHERE project_id='project' AND principal_id='operator'")
	cfg := cloud.PublicCloudProfile{Ref: ref, Config: publiccloud.Config{AccountID: f.account, Regions: []string{f.region}}}
	if f.vendor == provider.HuaweiECS {
		cfg.ProjectID, cfg.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
	} else {
		cfg.AccessKeyID, cfg.AccessKeySecret, cfg.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(profile, data, 0600); err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	run := func(args ...string) error {
		t.Helper()
		if !cloudmanager.ValidCommand(args) {
			t.Fatalf("unregistered cache backup command: %v", args)
		}
		return cloud.RunPublicCloud(t.Context(), db, args, f.vendor, profile, transport)
	}
	if err := run("scan-"+f.command, "tenant", f.vendor, f.region, "cache-instance"); err != nil {
		t.Fatal(err)
	}
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return db, api, run, cloud.InventoryScheduleExecutor(db, map[string]string{ref: profile}, transport)
}

func runCacheBackupSchedule(t *testing.T, db *sql.DB, api http.Handler, execute controller.Execute, f *cacheBackupFixture) {
	t.Helper()
	base := "/v1/tenants/tenant/projects/project/cloud-accounts/" + f.vendor + "/inventory-schedules"
	register := func(region, id string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return scheduleResponse(t, api, http.MethodPost, base, cacheBackupActor, "",
			fmt.Sprintf(`{"region":%q,"kind":"cache-backups","target_id":%q,"interval_seconds":600,"enabled":true}`, region, id), status)
	}
	register("global", f.id, http.StatusBadRequest)
	register(f.region, "", http.StatusBadRequest)
	item := decodeSchedule(t, register(f.region, f.id, http.StatusCreated))
	if item.Kind != controller.CacheBackupScheduleKind || item.TargetID != f.id {
		t.Fatalf("unbound cache backup schedule: %+v", item)
	}
	stop, wait := runManagedSchedule(t, db, execute)
	defer wait()
	defer stop()
	cutoff := time.Now().Add(12 * time.Second)
	for time.Now().Before(cutoff) {
		var outcome string
		if err := db.QueryRowContext(t.Context(), "SELECT COALESCE(last_outcome,'') FROM cmp_inventory_schedules WHERE schedule_id=$1", item.ID).Scan(&outcome); err != nil {
			t.Fatal(err)
		}
		if outcome == "success" {
			return
		}
		if outcome != "" {
			t.Fatalf("unexpected backup schedule outcome: %s", outcome)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("cache backup schedule did not complete")
}
