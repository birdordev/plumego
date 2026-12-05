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

func TestAcceptanceBucketLifecycleSchedules(t *testing.T) {
	for _, f := range bucketMutationFixtures() {
		t.Run(f.command, func(t *testing.T) {
			t.Parallel()
			checkBucketLifecycleSchedule(t, f)
		})
	}
}

func checkBucketLifecycleSchedule(t *testing.T, f *bucketFixture) {
	t.Helper()
	fixture := setupBucketSettingEnvironment(t, f)
	db, api, execute := fixture.db, fixture.api, fixture.execute
	const project = "/v1/tenants/tenant/projects/project/"
	bucketID := f.name + "@" + fixtureBucketOld
	path := project + "assets/object-buckets/" + url.PathEscape(bucketID) + "/lifecycle?account=" + f.vendor
	scheduleResponse(t, api, "GET", path, bucketScheduleToken, "", "", http.StatusNotFound)

	command := "refresh-" + f.command + "-bucket-lifecycle"
	args := []string{command, "tenant", f.vendor, bucketID}
	if vendor, _ := cloud.PublicCloudCommand(command); !cloudmanager.ValidCommand(args) || vendor != f.vendor {
		t.Fatalf("手动刷新命令映射到错误的厂商: %q", vendor)
	}
	if err := cloud.RunPublicCloud(t.Context(), db, args,
		f.vendor, fixture.profile, fixture.transport); err != nil {
		t.Fatal(err)
	}
	absent := readBucketLifecycle(t, api, path)
	if absent.Summary.Status != provider.BucketLifecycleUnconfigured {
		t.Fatalf("未配置响应错误: %+v", absent)
	}

	root := project + "cloud-accounts/" + f.vendor + "/inventory-schedules"
	body := func(region string) string {
		return fmt.Sprintf(`{"kind":%q,"region":%q,"interval_seconds":600,"enabled":true}`, controller.BucketLifecycleScheduleKind, region)
	}
	scheduleResponse(t, api, "POST", root, bucketScheduleToken, "", body(f.region), http.StatusBadRequest)
	schedule := decodeSchedule(t, scheduleResponse(t, api, "POST", root, bucketScheduleToken, "", body("global"), http.StatusCreated))
	f.lifecycleMode.Store(fixtureLifecycleThrottled)
	first := runBucketSettingBatch(t, db, execute, schedule.ID, 1)
	if first.outcome != "throttled" || first.cursor != f.names[1]+"@"+fixtureBucketOld || first.rejected != 0 || first.cooldown < 70 {
		t.Fatalf("限流时未提交已核验前缀或延迟账号: %+v", first)
	}
	before := readBucketLifecycle(t, api, path)
	want := provider.BucketLifecycle{
		Status: provider.BucketLifecycleActive, EnabledRules: 2, DisabledRules: 1, CurrentExpirationRules: 1,
		PreviousExpirationRules: 1, DeleteMarkerRules: 1, TransitionRules: 1, MultipartCleanupRules: 1,
	}
	if before.Summary != want || !before.ObservedAt.After(absent.ObservedAt) {
		t.Fatalf("生命周期摘要或刷新代次错误: %+v", before)
	}
	assertLifecycleCLI(t, api, f, bucketID, before)
	scheduleResponse(t, api, "GET", strings.Replace(path, "/project/", "/other/", 1), bucketScheduleToken, "", "", http.StatusNotFound)

	f.lifecycleMode.Store(fixtureLifecycleActive)
	bucketSweepSQL(t, db, "UPDATE cmp_inventory_account_dispatch SET cooldown_until=NULL")
	for fence := 2; fence <= 3; fence++ {
		dueBucketSweep(t, db, schedule.ID)
		progress := runBucketSettingBatch(t, db, execute, schedule.ID, fence)
		if progress.outcome != "success" || (fence == 3 && progress.cursor != "") || progress.rejected != 0 {
			t.Fatalf("生命周期限流续跑失败: %+v", progress)
		}
	}
	var observed int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_bucket_lifecycle").Scan(&observed); err != nil || observed != len(f.names) {
		t.Fatalf("盘点续跑遗漏桶: observed=%d error=%v", observed, err)
	}

	for index, mode := range []int32{fixtureLifecycleUnknownBucket, fixtureLifecycleDenied, fixtureLifecycleMalformed} {
		f.lifecycleMode.Store(mode)
		dueBucketSweep(t, db, schedule.ID)
		result := runBucketSettingBatch(t, db, execute, schedule.ID, index+4)
		if result.rejected == 0 || readBucketLifecycle(t, api, path) != before {
			t.Fatalf("未获证实的错误覆盖了旧观测: %+v", result)
		}
	}
	var freshness inventory.FreshnessReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", project+"governance/inventory-freshness",
		bucketScheduleToken, "", "", http.StatusOK), &freshness)
	if freshness.Summary.Total != 0 {
		t.Fatal("生命周期计划进入全量盘点统计")
	}
	bucketSweepSQL(t, db, "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE provider=$1", f.vendor)
	bucketSweepSQL(t, db, "UPDATE cmp_inventory_scopes SET credential_revision=credential_revision+1 WHERE kind='object-bucket'")
	scheduleResponse(t, api, "GET", path, bucketScheduleToken, "", "", http.StatusNotFound)
}

func readBucketLifecycle(t *testing.T, api http.Handler, path string) inventory.BucketLifecycleSnapshot {
	t.Helper()
	var snapshot inventory.BucketLifecycleSnapshot
	response := scheduleResponse(t, api, "GET", path, bucketScheduleToken, "", "", http.StatusOK)
	testsupport.DecodeProjectData(t, response, &snapshot)
	if snapshot.ObservedAt.IsZero() || strings.Contains(response.Body.String(), fixtureLifecyclePrivate) {
		t.Fatalf("生命周期响应泄露原文或缺少观测时间: %+v", snapshot)
	}
	return snapshot
}

func assertLifecycleCLI(t *testing.T, api http.Handler, f *bucketFixture, bucketID string, want inventory.BucketLifecycleSnapshot) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	err := commands.RunAssetsClient(t.Context(), []string{"bucket-lifecycle", "tenant", "project", bucketID, "--account", f.vendor},
		server.URL, bucketScheduleToken, &output, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	var actual inventory.BucketLifecycleSnapshot
	if err := json.Unmarshal(output.Bytes(), &actual); err != nil || actual.Summary != want.Summary || !actual.ObservedAt.Equal(want.ObservedAt) {
		t.Fatalf("生命周期 CLI 响应错误: %+v (%v)", actual, err)
	}
}
