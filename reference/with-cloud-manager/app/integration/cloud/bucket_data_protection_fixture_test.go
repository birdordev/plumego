package cloudtest

import (
	"database/sql"
	"slices"
	"testing"

	"with-cloud-manager/internal/inventory"
)

func seedBucketDataProtection(t *testing.T, db *sql.DB) {
	t.Helper()
	execFreshness(t, db, `
		INSERT INTO cmp_bucket_replication(scope_id,external_id,credential_revision,location,state,refresh_started_at,observed_at)
			SELECT scope_id,external_id,1,object_bucket->>'location',
				CASE name WHEN 'alpha-oss' THEN 'transitioning' WHEN 'beta-obs' THEN 'inactive' ELSE 'active' END,now(),
				CASE WHEN name='beta-obs' THEN now()-interval '2 days' ELSE now() END FROM cmp_inventory_objects;
		INSERT INTO cmp_bucket_lifecycle(scope_id,external_id,credential_revision,location,state,refresh_started_at,observed_at)
			SELECT scope_id,external_id,1,CASE WHEN name='owned-cos' THEN 'wrong-region' ELSE object_bucket->>'location' END,
				jsonb_build_object('status','active','enabled_rules',1,
					'current_expiration_rules',CASE WHEN name='beta-obs' THEN 0 ELSE 1 END,
					'previous_expiration_rules',CASE WHEN name='beta-obs' THEN 1 ELSE 0 END),now(),
				CASE WHEN name='beta-obs' THEN now()-interval '2 days' ELSE now() END FROM cmp_inventory_objects;
		INSERT INTO cmp_bucket_retention(scope_id,external_id,credential_revision,location,state,refresh_started_at,observed_at)
			SELECT scope_id,external_id,1,object_bucket->>'location',
				CASE name WHEN 'alpha-oss' THEN '{"state":"unconfigured"}'::jsonb
					WHEN 'beta-obs' THEN '{"state":"bucket_in_progress","period":10,"unit":"days"}'::jsonb
					ELSE '{"state":"object_lock"}'::jsonb END,now(),now() FROM cmp_inventory_objects`)
}

func assertBucketDataProtection(t *testing.T, read func(string) inventory.BucketProtectionReport, summary inventory.BucketProtectionSummary) {
	t.Helper()
	const path = bucketProtectionFixturePath
	for _, tc := range []struct {
		finding string
		want    []string
	}{
		{"replication_not_active", []string{"alpha-oss"}},
		{"replication_needs_observation", []string{"beta-obs", "paused-cos", "old-cos"}},
		{"lifecycle_expiration_configured", []string{"alpha-oss"}},
		{"lifecycle_needs_observation", []string{"beta-obs", "paused-cos", "old-cos", "owned-cos"}},
		{"retention_unconfigured", []string{"alpha-oss"}},
		{"retention_pending_lock", []string{"beta-obs"}},
		{"retention_incomplete", []string{"alpha-oss", "beta-obs"}},
		{"retention_needs_observation", []string{"paused-cos", "old-cos"}},
	} {
		report := read(path + "?finding=" + tc.finding)
		names := make([]string, len(report.Items))
		for index, item := range report.Items {
			names[index] = item.Name
		}
		if report.Summary != summary || !slices.Equal(names, tc.want) {
			t.Fatalf("finding %s returned names %v and summary %+v", tc.finding, names, report.Summary)
		}
	}
	const widened = "?finding=lifecycle_expiration_configured&window_seconds=259200"
	report := read(path + widened)
	if len(report.Items) != 2 || report.Summary.Lifecycle.Flagged != 2 || report.Items[1].Lifecycle.ExpirationConfigured == nil ||
		!*report.Items[1].Lifecycle.ExpirationConfigured || report.Items[1].Replication.State != "inactive" {
		t.Fatalf("wider window did not include previous-version expiration: %+v", report)
	}
}
