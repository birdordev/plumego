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

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceBucketReplicationSchedules(t *testing.T) {
	for _, f := range bucketMutationFixtures() {
		t.Run(f.command, func(t *testing.T) {
			t.Parallel()
			checkBucketReplicationSchedule(t, f)
		})
	}
}

func checkBucketReplicationSchedule(t *testing.T, f *bucketFixture) {
	t.Helper()
	db, api, execute := setupBucketSettingSweep(t, f)
	const project = "/v1/tenants/tenant/projects/project/"
	root := project + "cloud-accounts/" + f.vendor + "/inventory-schedules"
	body := func(region string) string {
		return fmt.Sprintf(`{"kind":%q,"region":%q,"interval_seconds":600,"enabled":true}`, controller.BucketReplicationScheduleKind, region)
	}
	scheduleResponse(t, api, "POST", root, bucketScheduleToken, "", body(f.region), http.StatusBadRequest)
	schedule := decodeSchedule(t, scheduleResponse(t, api, "POST", root, bucketScheduleToken, "", body("global"), http.StatusCreated))

	f.replicationMode.Store(fixtureReplicationActive)
	first := runBucketSettingBatch(t, db, execute, schedule.ID, 1)
	if first.outcome != "success" || first.cursor == "" || first.rejected != 0 {
		t.Fatalf("scheduled replication did not publish the first batch: %+v", first)
	}
	dueBucketSweep(t, db, schedule.ID)
	last := runBucketSettingBatch(t, db, execute, schedule.ID, 2)
	if last.outcome != "success" || last.cursor != "" || last.rejected != 0 {
		t.Fatalf("scheduled replication did not finish the round: %+v", last)
	}
	bucketID := f.name + "@" + fixtureBucketOld
	path := project + "assets/object-buckets/" + url.PathEscape(bucketID) + "/replication?account=" + f.vendor
	read := func() inventory.BucketReplicationSnapshot {
		t.Helper()
		var snapshot inventory.BucketReplicationSnapshot
		res := scheduleResponse(t, api, "GET", path, bucketScheduleToken, "", "", http.StatusOK)
		testsupport.DecodeProjectData(t, res, &snapshot)
		if snapshot.State != provider.BucketReplicationActive || snapshot.ObservedAt.IsZero() ||
			strings.Contains(res.Body.String(), "fixture-private-destination") {
			t.Fatalf("unexpected replication snapshot: %+v", snapshot)
		}
		return snapshot
	}
	before := read()
	scheduleResponse(t, api, "GET", strings.Replace(path, "/project/", "/other/", 1), bucketScheduleToken, "", "", http.StatusNotFound)
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := commands.RunAssetsClient(t.Context(), []string{"bucket-replication", "tenant", "project", bucketID, "--account", f.vendor},
		server.URL, bucketScheduleToken, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var cli inventory.BucketReplicationSnapshot
	if err := json.Unmarshal(output.Bytes(), &cli); err != nil || !cli.ObservedAt.Equal(before.ObservedAt) || cli.State != before.State {
		t.Fatalf("CLI replication snapshot: %+v, %v", cli, err)
	}

	for index, mode := range []int32{fixtureReplicationUnknownBucket, fixtureReplicationDenied} {
		f.replicationMode.Store(mode)
		dueBucketSweep(t, db, schedule.ID)
		progress := runBucketSettingBatch(t, db, execute, schedule.ID, index+3)
		if progress.rejected == 0 || !read().ObservedAt.Equal(before.ObservedAt) {
			t.Fatalf("unavailable replication replaced the verified snapshot: %+v", progress)
		}
	}
	var freshness inventory.FreshnessReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", project+"governance/inventory-freshness",
		bucketScheduleToken, "", "", http.StatusOK), &freshness)
	if freshness.Summary.Total != 0 {
		t.Fatal("replication schedule entered full inventory counts")
	}
	bucketSweepSQL(t, db, "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE provider=$1", f.vendor)
	bucketSweepSQL(t, db, "UPDATE cmp_inventory_scopes SET credential_revision=credential_revision+1 WHERE kind='object-bucket'")
	scheduleResponse(t, api, "GET", path, bucketScheduleToken, "", "", http.StatusNotFound)
}
