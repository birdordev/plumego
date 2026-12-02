package cloudtest

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceHybridInventoryRecovery(t *testing.T) {
	for _, vendor := range []struct {
		name, region, identity, profile string
	}{
		{"aws-ec2", "us-east-1", "aws:123456789012", `{"credential_ref":"fixture/hybrid","region":"us-east-1",
			"role_arn":"arn:aws:iam::123456789012:role/inventory","external_id":"fixture-external"}`},
		{"openstack", "RegionOne", "site:project", `{"credential_ref":"fixture/hybrid","site":"site","project":"project",
			"identity_url":"https://keystone.example.invalid/v3","endpoint_origins":["https://nova.example.invalid"],
			"application_id":"fixture-application","secret":"fixture-secret"}`},
	} {
		t.Run(vendor.name, func(t *testing.T) {
			ctx, db := t.Context(), dbtest.Open(t)
			seedInventoryProviderProject(t, db)
			task := registerHybridInventorySchedule(t, db, vendor.name, vendor.region, vendor.identity)
			dir := t.TempDir()
			if vendor.name == "aws-ec2" {
				setHybridAWSWorkloadCredentials(t, dir)
			}
			profile := filepath.Join(dir, "inventory.json")
			if err := os.WriteFile(profile, []byte(vendor.profile), 0o600); err != nil {
				t.Fatal(err)
			}
			fixture := &hybridInventoryFixture{t: t}
			execute := cloud.InventoryScheduleExecutor(db, map[string]string{task.CredentialRef: profile}, fixture)
			attempt := func(status int, firstReads int32, failure provider.FailureKind) {
				t.Helper()
				fixture.pageStatus.Store(int32(status))
				before := fixture.firstPages.Load()
				_, err := execute(ctx, task)
				if failure == "" && err != nil || failure != "" && !provider.IsFailure(err, failure) {
					t.Fatalf("attempt with HTTP %d: unexpected result %v", status, err)
				}
				if diff := fixture.firstPages.Load() - before; diff != firstReads {
					t.Fatalf("attempt with HTTP %d read %d first pages, want %d", status, diff, firstReads)
				}
				if failure == provider.Throttled {
					var result *provider.Failure
					if !errors.As(err, &result) || result.RetryAfter != 2*time.Minute {
						t.Fatalf("Retry-After was not carried to the scheduler: %+v", result)
					}
				}
				if failure == provider.Unauthorized && !provider.IsRemoteAuthorizationDenial(err) {
					t.Fatal("a remote authorization denial was reported as a local failure")
				}
			}

			attempt(http.StatusOK, 1, "")
			baseline := readHybridInventoryState(t, db, task.Key)
			assertHybridInventoryState(t, baseline, "", false)
			var since time.Time
			if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&since); err != nil {
				t.Fatal(err)
			}
			assertHybridRepeat(t, db, task, since, 0, 0)

			attempt(http.StatusServiceUnavailable, 1, provider.Transient)
			partial := readHybridInventoryState(t, db, task.Key)
			assertHybridInventoryState(t, partial, "next-asset", true)
			if partial.generation <= baseline.generation || !partial.completed.Equal(baseline.completed) {
				t.Fatalf("transient failure changed the completion evidence: before=%+v after=%+v", baseline, partial)
			}

			attempt(http.StatusTooManyRequests, 0, provider.Throttled)
			throttled := readHybridInventoryState(t, db, task.Key)
			assertHybridInventoryState(t, throttled, "next-asset", true)
			if throttled.generation != partial.generation || !throttled.completed.Equal(baseline.completed) {
				t.Fatalf("throttling replaced the committed checkpoint: %+v", throttled)
			}

			attempt(http.StatusForbidden, 0, provider.Unauthorized)
			revoked := readHybridInventoryState(t, db, task.Key)
			assertHybridInventoryState(t, revoked, "", false)
			if !revoked.completed.Equal(baseline.completed) {
				t.Fatalf("authorization denial changed the last completion: %+v", revoked)
			}
			assertHybridRepeat(t, db, task, since, 0, 0)

			attempt(http.StatusOK, 1, "")
			recovered := readHybridInventoryState(t, db, task.Key)
			assertHybridInventoryState(t, recovered, "", false)
			if recovered.generation <= partial.generation || !recovered.completed.After(baseline.completed) {
				t.Fatalf("recovery did not finish a new full generation: %+v", recovered)
			}
			assertHybridRepeat(t, db, task, since, 1, 0)
			attempt(http.StatusOK, 1, "")
			assertHybridInventoryState(t, readHybridInventoryState(t, db, task.Key), "", false)
			assertHybridRepeat(t, db, task, since, 0, 1)
		})
	}
}

func registerHybridInventorySchedule(t *testing.T, db *sql.DB, vendor, region, remote string) controller.Task {
	t.Helper()
	task := controller.Task{
		Provider: vendor, CredentialRef: "fixture/hybrid", CredentialRevision: 1, ScheduleKind: "instance",
		Key: inventory.Key{Tenant: "tenant", Account: "hybrid", Region: region, Kind: provider.Instance},
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_cloud_accounts
		(tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode,credential_revision)
		VALUES ('tenant','hybrid','project',$1,$2,$3,'read_only',1)`, vendor, task.CredentialRef, remote); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), `INSERT INTO cmp_inventory_schedules
		(tenant_id,account_id,region,kind,interval_seconds,fence,lease_until)
		VALUES ('tenant','hybrid',$1,'instance',300,1,now()+interval '5 minutes')
		RETURNING schedule_id,fence`, region).Scan(&task.Lease.ID, &task.Lease.Fence); err != nil {
		t.Fatal(err)
	}
	return task
}

type hybridInventoryState struct {
	cursor                    string
	generation                int64
	running                   bool
	completed                 time.Time
	objects, missingOrRemoved int
}

func readHybridInventoryState(t *testing.T, db *sql.DB, key inventory.Key) hybridInventoryState {
	t.Helper()
	var state hybridInventoryState
	err := db.QueryRowContext(t.Context(), `SELECT s.cursor,s.generation,s.running,s.completed_at,
		count(*),count(*) FILTER (WHERE o.missing_generation IS NOT NULL OR o.removed_at IS NOT NULL)
		FROM cmp_inventory_scopes s JOIN cmp_inventory_objects o USING (scope_id)
		WHERE (s.tenant_id,s.account_id,s.region,s.kind)=($1,$2,$3,$4)
		GROUP BY s.scope_id`, key.Tenant, key.Account, key.Region, key.Kind).
		Scan(&state.cursor, &state.generation, &state.running, &state.completed, &state.objects, &state.missingOrRemoved)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func assertHybridInventoryState(t *testing.T, state hybridInventoryState, cursor string, running bool) {
	t.Helper()
	if state.cursor != cursor || state.running != running || state.objects != 2 || state.missingOrRemoved != 0 {
		t.Fatalf("inventory state = %+v, want cursor %q, running %t and two visible assets", state, cursor, running)
	}
}

func assertHybridRepeat(t *testing.T, db *sql.DB, task controller.Task, since time.Time, once, twice int64) {
	t.Helper()
	report, err := inventory.NewStore(db).Freshness(t.Context(), vSphereFixtureBearer, inventory.FreshnessQuery{
		Tenant: task.Key.Tenant, Project: "project", Account: task.Key.Account, Provider: task.Provider,
		ScopeFingerprint: true, RepeatSince: since.UTC(), Window: inventory.DefaultFreshnessWindow, Limit: inventory.DefaultFreshnessLimit,
	})
	if err != nil || report.RepeatSummary == nil || report.RepeatSummary.CompletedOnce != once || report.RepeatSummary.CompletedTwice != twice {
		t.Fatalf("repeat evidence = %+v, err=%v, want once=%d twice=%d", report.RepeatSummary, err, once, twice)
	}
}

func setHybridAWSWorkloadCredentials(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "no-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "no-credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "FIXTUREWORKLOADKEY")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-workload-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
}
