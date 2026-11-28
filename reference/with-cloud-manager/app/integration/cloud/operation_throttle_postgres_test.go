package cloudtest

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePriorityCloudOperationThrottle(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			db := dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
				t.Fatal(err)
			}
			fixture := target.fixture()
			seedPowerDrillData(t, db, fixture, target.parked)
			var throttled atomic.Bool
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				limited := r.Header.Get("X-TC-Action") == "DescribeInstances" ||
					r.Header.Get("X-ACS-Action") == "DescribeInstances" ||
					(target.provider == provider.HuaweiECS && r.Host == target.hosts[0] && r.Method == http.MethodPost)
				if !limited || !throttled.CompareAndSwap(false, true) {
					fixture.serve(t, w, r)
					return
				}
				check := httptest.NewRecorder()
				fixture.serve(t, check, r)
				if check.Code != http.StatusOK {
					t.Errorf("provider request failed signature or target validation: %d", check.Code)
				}
				var body string
				switch target.provider {
				case provider.TencentCVM:
					body = `{"Response":{"Error":{"Code":"RequestLimitExceeded.Test"}}}`
				case provider.AlibabaECS:
					body = `{"Code":"Throttling.User"}`
				case provider.HuaweiECS:
					w.Header().Set("Retry-After", "70")
					w.WriteHeader(http.StatusTooManyRequests)
				}
				if body != "" {
					if _, err := fmt.Fprint(w, body); err != nil {
						t.Error(err)
					}
				}
			}))
			defer server.Close()
			endpoint, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			profile := pitrWorkerProfile(t, fixture)
			transport := cloudFixtureTransport{endpoint, server.Client().Transport}
			worker := startPITRWorker(t, db, profile, "dispatch", transport)
			defer worker()
			accepted := submitPITRPower(t, pitrAPI(t, db), fixture, "start", "cooldown-start")
			wantStatus, wantSends, minDelay := "queued", int32(0), 10*time.Second
			if target.provider == provider.HuaweiECS {
				wantStatus, wantSends, minDelay = "observing", 1, 65*time.Second
			}
			pitrWait(t, "persisted provider cooldown", func(ctx context.Context) (bool, error) {
				var ready bool
				err := db.QueryRowContext(ctx, `SELECT EXISTS(
					SELECT 1 FROM cmp_operation_account_cooldowns AS c
					JOIN cmp_instance_operations AS o USING (tenant_id,account_id)
					JOIN cmp_operation_tasks AS t ON t.id=o.operation_id
					WHERE o.operation_id=$1 AND o.status=$2 AND t.status='queued' AND t.attempts=1
					AND c.retry_at>clock_timestamp()+$3::bigint*interval '1 second')`,
					accepted.ID, wantStatus, int64(minDelay/time.Second)).Scan(&ready)
				return ready, err
			})
			worker()
			if got := fixture.writes.Load(); got != wantSends {
				t.Fatalf("requests sent while throttled: %d want %d", got, wantSends)
			}
			pitrExec(t, db, `UPDATE cmp_operation_account_cooldowns SET retry_at=clock_timestamp()-interval '1 second'`)
			resume := startPITRWorker(t, db, profile, "dispatch", transport)
			defer resume()
			waitPITRDone(t, db, accepted.ID)
			if got := fixture.writes.Load(); got != 1 {
				t.Fatalf("operation did not converge with one provider mutation: sends=%d", got)
			}
		})
	}
}

func elapseOperationCooldown(t *testing.T, db *sql.DB, operation string) {
	t.Helper()
	pitrWait(t, "operation cooldown before advancing fixture time", func(ctx context.Context) (bool, error) {
		result, err := db.ExecContext(ctx, `UPDATE cmp_operation_account_cooldowns AS c
			SET retry_at=clock_timestamp()-interval '1 second'
			FROM cmp_operation_tasks AS t JOIN cmp_instance_operations AS o ON (o.tenant_id,o.operation_id)=(t.tenant_id,t.id)
			LEFT JOIN cmp_image_copy_intents AS i ON i.operation_id=o.operation_id
			WHERE t.id=$1 AND t.status='queued' AND c.tenant_id=t.tenant_id
			AND c.account_id IN (o.account_id,i.source_account) AND c.retry_at>clock_timestamp()`, operation)
		if err != nil {
			return false, err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed != 0 {
			return changed > 0, err
		}
		_, err = db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET available_at=clock_timestamp()
			WHERE id=$1 AND status='queued' AND available_at>clock_timestamp()`, operation)
		return false, err
	})
}
