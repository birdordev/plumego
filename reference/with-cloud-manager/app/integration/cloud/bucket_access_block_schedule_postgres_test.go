package cloudtest

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceBucketPublicAccessBlockSchedule(t *testing.T) {
	for _, f := range bucketMutationFixtures() {
		t.Run(f.command, func(t *testing.T) {
			t.Parallel()
			db, api, execute := setupBucketSettingSweep(t, f)
			const base = "/v1/tenants/tenant/projects/project/"
			schedules := base + "cloud-accounts/" + f.vendor + "/inventory-schedules"
			register := func(region string, status int) controller.Schedule {
				t.Helper()
				response := scheduleResponse(t, api, http.MethodPost, schedules, bucketScheduleToken, "",
					fmt.Sprintf(`{"region":%q,"kind":%q,"interval_seconds":600,"enabled":true}`, region, controller.BucketPublicAccessBlockScheduleKind), status)
				if status == http.StatusCreated {
					return decodeSchedule(t, response)
				}
				return controller.Schedule{}
			}
			read := func(finding string) inventory.BucketProtectionReport {
				t.Helper()
				var report inventory.BucketProtectionReport
				testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet,
					base+"governance/bucket-protection?finding="+finding, bucketScheduleToken, "", "", http.StatusOK), &report)
				return report
			}
			if f.vendor == provider.TencentCVM {
				register("global", http.StatusBadRequest)
				report := read("public_access_block_needs_observation")
				if report.Summary.Total == 0 || report.Summary.PublicAccessBlock.NotApplicable != report.Summary.Total || len(report.Items) != 0 {
					t.Fatalf("COS was incorrectly included in bucket block findings: %+v", report)
				}
				return
			}
			register(f.region, http.StatusBadRequest)
			schedule := register("global", http.StatusCreated)
			var throttled atomic.Bool
			throttled.Store(true)
			f.settingFault = func(w http.ResponseWriter, r *http.Request, name string) bool {
				if r.URL.RawQuery != "publicAccessBlock" {
					return false
				}
				if name == f.names[2] && throttled.Load() {
					w.Header().Set("Retry-After", "75")
					w.WriteHeader(http.StatusTooManyRequests)
					return true
				}
				if _, err := fmt.Fprint(w, fixtureBucketBlockConfig(f.vendor, name != f.names[0])); err != nil {
					t.Error(err)
				}
				return true
			}
			batch := runBucketSettingBatch(t, db, execute, schedule.ID, 1)
			if batch.outcome != "throttled" || batch.cursor != f.names[1]+"@"+fixtureBucketOld || batch.cooldown < 70 {
				t.Fatalf("bucket block sweep lost verified prefix or cooldown: %+v", batch)
			}
			report := read("public_access_block_incomplete")
			count := report.Summary.PublicAccessBlock
			if count.Fresh != 2 || count.Flagged != 1 || count.NotApplicable != 0 ||
				len(report.Items) != 1 || report.Items[0].Name != f.names[0] || count.Unobserved != report.Summary.Total-2 {
				t.Fatalf("bucket block summary and finding disagree: %+v", report)
			}
			var freshness inventory.FreshnessReport
			testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, base+"governance/inventory-freshness",
				bucketScheduleToken, "", "", http.StatusOK), &freshness)
			if freshness.Summary.Total != 0 {
				t.Fatal("bucket block sweep was counted as a full inventory scan")
			}
			bucketSweepSQL(t, db, "UPDATE cmp_bucket_public_access_block SET observed_at=now()-interval '2 days'")
			report = read("public_access_block_needs_observation")
			if report.Summary.PublicAccessBlock.Stale != 2 || report.Summary.PublicAccessBlock.Flagged != 0 || int64(len(report.Items)) != report.Summary.Total {
				t.Fatalf("stale and unobserved evidence was not reported correctly: %+v", report)
			}
			throttled.Store(false)
			bucketSweepSQL(t, db, "UPDATE cmp_inventory_account_dispatch SET cooldown_until=NULL")
			for fence := 2; fence <= 3; fence++ {
				dueBucketSweep(t, db, schedule.ID)
				batch = runBucketSettingBatch(t, db, execute, schedule.ID, fence)
				if batch.outcome != "success" || batch.rejected != 0 {
					t.Fatalf("bucket access block resume failed: %+v", batch)
				}
			}
			report = read("public_access_block_needs_observation")
			if batch.cursor != "" || report.Summary.PublicAccessBlock.Stale != 2 || report.Summary.PublicAccessBlock.Fresh != report.Summary.Total-2 ||
				len(report.Items) != 2 {
				t.Fatalf("resumed sweep did not close coverage without overwriting its verified prefix: %+v, %+v", batch, report)
			}
			bucketSweepSQL(t, db, "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE provider=$1", f.vendor)
			bucketSweepSQL(t, db, "UPDATE cmp_inventory_scopes SET credential_revision=credential_revision+1 WHERE kind='object-bucket'")
			report = read("public_access_block_needs_observation")
			if report.Summary.PublicAccessBlock.Unobserved != report.Summary.Total || report.Items[0].PublicAccessBlock.State != "" {
				t.Fatalf("bucket block evidence survived credential rotation: %+v", report)
			}
		})
	}
}
