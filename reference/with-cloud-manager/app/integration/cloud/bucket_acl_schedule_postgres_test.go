package cloudtest

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceBucketACLSchedulesAndAlerts(t *testing.T) {
	for _, f := range bucketMutationFixtures() {
		t.Run(f.command, func(t *testing.T) {
			t.Parallel()
			checkBucketACLWorkflow(t, f)
		})
	}
}

func checkBucketACLWorkflow(t *testing.T, f *bucketFixture) {
	t.Helper()
	db, api, execute := setupBucketSettingSweep(t, f)
	const base = "/v1/tenants/tenant/projects/project/"
	schedules := base + "cloud-accounts/" + f.vendor + "/inventory-schedules"
	register := func(region string, want int) *httptest.ResponseRecorder {
		t.Helper()
		return scheduleResponse(t, api, http.MethodPost, schedules, bucketScheduleToken, "",
			fmt.Sprintf(`{"region":%q,"kind":%q,"interval_seconds":600,"enabled":true}`, region, controller.BucketACLScheduleKind), want)
	}
	register(f.region, http.StatusBadRequest)
	schedule := decodeSchedule(t, register("global", http.StatusCreated))
	var freshness inventory.FreshnessReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, base+"governance/inventory-freshness",
		bucketScheduleToken, "", "", http.StatusOK), &freshness)
	if freshness.Summary.Total != 0 {
		t.Fatal("ACL schedule was counted as a full inventory scan")
	}
	var publicAndThrottled atomic.Bool
	publicAndThrottled.Store(true)
	f.settingFault = func(w http.ResponseWriter, r *http.Request, name string) bool {
		if r.URL.RawQuery != "acl" {
			return false
		}
		mode := "private"
		if publicAndThrottled.Load() {
			switch name {
			case f.names[0]:
				mode = "public"
			case f.names[2]:
				w.Header().Set("Retry-After", "75")
				w.WriteHeader(http.StatusTooManyRequests)
				return true
			}
		}
		if _, err := fmt.Fprint(w, f.fixtureACL(mode, true)); err != nil {
			t.Error(err)
		}
		return true
	}
	first := runBucketSettingBatch(t, db, execute, schedule.ID, 1)
	if first.outcome != "throttled" || first.cursor != f.names[1]+"@"+fixtureBucketOld || first.cooldown < 70 {
		t.Fatalf("ACL throttle dropped the verified prefix or account cooldown: %+v", first)
	}
	readACLReport(t, api, base, "acl_public", 2, 1, 1)
	checkACLAlert(t, db, api, base, "project", true)
	checkACLAlert(t, db, api, strings.Replace(base, "/project/", "/other/", 1), "other", false)
	bucket := base + "assets/object-buckets/" + url.PathEscape(f.names[0]+"@"+fixtureBucketOld) + "/acl?account=" + f.vendor
	scheduleResponse(t, api, http.MethodGet, bucket, bucketScheduleToken, "", "", http.StatusOK)
	scheduleResponse(t, api, http.MethodGet, strings.Replace(bucket, "/project/", "/other/", 1), bucketScheduleToken, "", "", http.StatusNotFound)

	bucketSweepSQL(t, db, "UPDATE cmp_bucket_acl SET observed_at=now()-interval '2 days'")
	readACLReport(t, api, base, "acl_public", 0, 0, 0)
	readACLReport(t, api, base, "acl_needs_observation", 0, 0, len(f.names))
	checkACLAlert(t, db, api, base, "project", true)

	publicAndThrottled.Store(false)
	bucketSweepSQL(t, db, "UPDATE cmp_inventory_account_dispatch SET cooldown_until=NULL")
	for fence := 2; fence <= 4; fence++ {
		dueBucketSweep(t, db, schedule.ID)
		progress := runBucketSettingBatch(t, db, execute, schedule.ID, fence)
		if progress.outcome != "success" || progress.rejected != 0 {
			t.Fatalf("ACL resume failed: %+v", progress)
		}
	}
	readACLReport(t, api, base, "acl_public", len(f.names), 0, 0)
	checkACLAlert(t, db, api, base, "project", false)
	bucketSweepSQL(t, db, "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE provider=$1", f.vendor)
	bucketSweepSQL(t, db, "UPDATE cmp_inventory_scopes SET credential_revision=credential_revision+1 WHERE kind='object-bucket'")
	readACLReport(t, api, base, "acl_needs_observation", 0, 0, len(f.names))
	scheduleResponse(t, api, http.MethodGet, bucket, bucketScheduleToken, "", "", http.StatusNotFound)
}

func readACLReport(t *testing.T, api http.Handler, base, finding string, fresh, flagged, items int) {
	t.Helper()
	var report inventory.BucketProtectionReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet,
		base+"governance/bucket-protection?finding="+finding, bucketScheduleToken, "", "", http.StatusOK), &report)
	counts := report.Summary.ACL
	if counts.Fresh != int64(fresh) || counts.Flagged != int64(flagged) || len(report.Items) != items ||
		counts.Fresh+counts.Stale+counts.Unobserved != report.Summary.Total {
		t.Fatalf("ACL report coverage mismatch for %s: counts=%+v rows=%d", finding, counts, len(report.Items))
	}
}

func checkACLAlert(t *testing.T, db *sql.DB, api http.Handler, base, project string, active bool) {
	t.Helper()
	bucketSweepSQL(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp() +
		CASE WHEN project_id=$1 THEN interval '-1 second' ELSE interval '1 hour' END`, project)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	if worked, err := store.EvaluateNext(t.Context()); err != nil || !worked {
		t.Fatalf("bucket ACL alert evaluation: worked=%t error=%v", worked, err)
	}
	var list alerts.Page
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, base+"alerts?rule=bucket_acl_public",
		bucketScheduleToken, "", "", http.StatusOK), &list)
	if active != (len(list.Items) == 1) || len(list.Items) > 1 || active && list.Items[0].SourceStatus != "acl_public" {
		t.Fatalf("unexpected ACL alerts: %+v", list.Items)
	}
}
