package cloudtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceBucketRetentionSchedules(t *testing.T) {
	for _, f := range bucketMutationFixtures() {
		t.Run(f.command, func(t *testing.T) {
			t.Parallel()
			checkBucketRetentionSchedule(t, f)
		})
	}
}

func checkBucketRetentionSchedule(t *testing.T, f *bucketFixture) {
	t.Helper()
	fixture := setupBucketSettingEnvironment(t, f)
	db, api, execute := fixture.db, fixture.api, fixture.execute
	const project = "/v1/tenants/tenant/projects/project/"
	bucketID := f.name + "@" + fixtureBucketOld
	path := project + "assets/object-buckets/" + url.PathEscape(bucketID) + "/retention?account=" + f.vendor
	scheduleResponse(t, api, "GET", path, bucketScheduleToken, "", "", http.StatusNotFound)

	refresh := func(want provider.BucketRetention) {
		t.Helper()
		args := []string{"refresh-" + f.command + "-bucket-retention", "tenant", f.vendor, bucketID}
		if vendor, _ := cloud.PublicCloudCommand(args[0]); !cloudmanager.ValidCommand(args) || vendor != f.vendor {
			t.Fatalf("桶保留刷新命令不匹配: %s", args[0])
		}
		if err := cloud.RunPublicCloud(t.Context(), db, args, f.vendor, fixture.profile, fixture.transport); err != nil {
			t.Fatal(err)
		}
		if actual := readBucketRetention(t, api, path); actual.Retention != want {
			t.Fatalf("手动刷新保留策略错误: %+v, want %+v", actual, want)
		}
	}
	refresh(provider.BucketRetention{State: provider.BucketRetentionUnconfigured})
	f.retentionMode.Store(fixtureRetentionNoDefault)
	refresh(provider.BucketRetention{State: provider.BucketRetentionObjectLock})
	if f.vendor == provider.AlibabaECS {
		objectReads := f.objectWormReads.Load()
		f.retentionMode.Store(fixtureRetentionBucketPending)
		refresh(provider.BucketRetention{State: provider.BucketRetentionInProgress, Period: 90, Unit: "days"})
		f.retentionMode.Store(fixtureRetentionBucketLocked)
		refresh(provider.BucketRetention{State: provider.BucketRetentionLocked, Period: 90, Unit: "days"})
		if objectReads != 2 || f.objectWormReads.Load() != objectReads {
			t.Fatal("桶级保留状态触发了不必要的 ObjectWorm 读取")
		}
	}

	root := project + "cloud-accounts/" + f.vendor + "/inventory-schedules"
	body := func(region string) string {
		return fmt.Sprintf(`{"kind":%q,"region":%q,"interval_seconds":600,"enabled":true}`, controller.BucketRetentionScheduleKind, region)
	}
	scheduleResponse(t, api, "POST", root, bucketScheduleToken, "", body(f.region), http.StatusBadRequest)
	schedule := decodeSchedule(t, scheduleResponse(t, api, "POST", root, bucketScheduleToken, "", body("global"), http.StatusCreated))
	f.retentionMode.Store(fixtureRetentionThrottled)
	first := runBucketSettingBatch(t, db, execute, schedule.ID, 1)
	if first.outcome != "throttled" || first.cursor != f.names[1]+"@"+fixtureBucketOld || first.rejected != 0 || first.cooldown < 70 {
		t.Fatalf("保留盘点限流时没有提交已验证前缀: %+v", first)
	}
	before := readBucketRetention(t, api, path)
	want := provider.BucketRetention{State: provider.BucketRetentionObjectLock, Period: 30, Unit: "days"}
	if f.vendor != provider.TencentCVM {
		want.Period, want.Unit = 2, "years"
	}
	if before.Retention != want {
		t.Fatalf("保留期或单位错误: %+v", before)
	}
	assertBucketRetentionCLI(t, api, f.vendor, bucketID, before)
	scheduleResponse(t, api, "GET", strings.Replace(path, "/project/", "/other/", 1), bucketScheduleToken, "", "", http.StatusNotFound)

	f.retentionMode.Store(fixtureRetentionDefault)
	bucketSweepSQL(t, db, "UPDATE cmp_inventory_account_dispatch SET cooldown_until=NULL")
	for fence := 2; fence <= 3; fence++ {
		dueBucketSweep(t, db, schedule.ID)
		progress := runBucketSettingBatch(t, db, execute, schedule.ID, fence)
		if progress.outcome != "success" || (fence == 3 && progress.cursor != "") || progress.rejected != 0 {
			t.Fatalf("保留盘点续跑失败: %+v", progress)
		}
	}
	var observed int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_bucket_retention").Scan(&observed); err != nil || observed != len(f.names) {
		t.Fatalf("续跑遗漏存储桶: observed=%d error=%v", observed, err)
	}

	for index, mode := range []int32{fixtureRetentionUnknownBucket, fixtureRetentionDenied, fixtureRetentionUnavailable} {
		f.retentionMode.Store(mode)
		dueBucketSweep(t, db, schedule.ID)
		result := runBucketSettingBatch(t, db, execute, schedule.ID, index+4)
		if result.rejected == 0 || readBucketRetention(t, api, path) != before {
			t.Fatalf("未知返回覆盖上一份保留观测: %+v", result)
		}
	}
	var freshness inventory.FreshnessReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", project+"governance/inventory-freshness",
		bucketScheduleToken, "", "", http.StatusOK), &freshness)
	if freshness.Summary.Total != 0 {
		t.Fatal("合规保留计划进入全量盘点统计")
	}
	bucketSweepSQL(t, db, "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE provider=$1", f.vendor)
	bucketSweepSQL(t, db, "UPDATE cmp_inventory_scopes SET credential_revision=credential_revision+1 WHERE kind='object-bucket'")
	scheduleResponse(t, api, "GET", path, bucketScheduleToken, "", "", http.StatusNotFound)
}

func readBucketRetention(t *testing.T, api http.Handler, path string) inventory.BucketRetentionSnapshot {
	t.Helper()
	var snapshot inventory.BucketRetentionSnapshot
	response := scheduleResponse(t, api, "GET", path, bucketScheduleToken, "", "", http.StatusOK)
	testsupport.DecodeProjectData(t, response, &snapshot)
	if snapshot.ObservedAt.IsZero() || strings.Contains(response.Body.String(), fixtureRetentionPrivate) {
		t.Fatalf("保留策略响应泄露原文或缺少观测时间: %+v", snapshot)
	}
	return snapshot
}

func assertBucketRetentionCLI(t *testing.T, api http.Handler, vendor, id string, want inventory.BucketRetentionSnapshot) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	err := commands.RunAssetsClient(t.Context(), []string{"bucket-retention", "tenant", "project", id, "--account", vendor},
		server.URL, bucketScheduleToken, &output, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	var actual inventory.BucketRetentionSnapshot
	if err := json.Unmarshal(output.Bytes(), &actual); err != nil || actual.Retention != want.Retention || !actual.ObservedAt.Equal(want.ObservedAt) {
		t.Fatalf("保留策略 CLI 响应错误: %+v (%v)", actual, err)
	}
}
