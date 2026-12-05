package operations

import (
	"context"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
)

func TestAcceptanceOperationWorkerSkipsLockedExpiredTasks(t *testing.T) {
	for _, scenario := range []struct{ pool, action, otherAction string }{
		{"all", "start", ""},
		{"short", "start", "delete"},
		{"long", "delete", "start"},
	} {
		t.Run(scenario.pool, func(t *testing.T) {
			fixture := prepareWorkerPoolFixture(t)
			ctx, db := t.Context(), fixture.db
			store, err := NewStore(db).WithTenantRotation().WithWorkerPool(scenario.pool)
			if err != nil {
				t.Fatal(err)
			}
			now, err := store.dbTime(ctx)
			if err != nil {
				t.Fatal(err)
			}
			fixture.seed("hot", "locked-expiry", scenario.action, 1, 100, now.Add(-time.Hour))
			fixture.seed("hot", "lost-lease", scenario.action, 1, 100, now.Add(-time.Hour))
			fixture.seed("hot", "active-lease", scenario.action, 1, 100, now.Add(-time.Hour))
			fixture.seed("quiet", "ready", scenario.action, 1, 1, now)
			fixture.exec(`UPDATE cmp_operation_tasks SET expires_at=$1 WHERE tenant_id='hot'`, now)
			fixture.exec(`UPDATE cmp_operation_tasks SET status='leased',lease_owner='owner',attempts=1,
				lease_until=CASE WHEN id='lost-lease-1' THEN $1::timestamptz-interval '1 minute' ELSE $1::timestamptz+interval '1 minute' END
				WHERE id IN ('lost-lease-1','active-lease-1')`, now)
			if scenario.otherAction != "" {
				fixture.seed("hot", "other-pool-expiry", scenario.otherAction, 1, 100, now.Add(-time.Hour))
				fixture.exec(`UPDATE cmp_operation_tasks SET expires_at=$1 WHERE id='other-pool-expiry-1'`, now)
			}
			lock, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = lock.Rollback() }()
			var id string
			if err := lock.QueryRowContext(ctx, `SELECT id FROM cmp_operation_tasks WHERE id='locked-expiry-1' FOR UPDATE`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			reserve := func(owner string) ([]mq.Task, error) {
				claim, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				return store.reserveWorkerTask(claim, mq.ReserveOptions{
					Topics: []string{topic}, Limit: 1, Now: now, ConsumerID: owner, Lease: time.Minute,
				})
			}
			started := time.Now()
			tasks, err := reserve("healthy-worker")
			if err != nil || len(tasks) != 1 || tasks[0].ID != "ready-1" || tasks[0].TenantID != "quiet" {
				t.Fatalf("锁住的热点过期任务阻塞了其他租户，领取耗时 %s，任务数 %d，错误 %v", time.Since(started), len(tasks), err)
			}
			t.Logf("持有过期任务行锁时，后到租户领取耗时 %s", time.Since(started))
			assertTask := func(id, status string, attempts int, leased bool) {
				t.Helper()
				var match bool
				err := db.QueryRowContext(ctx, `SELECT status=$2 AND attempts=$3 AND (lease_owner IS NOT NULL)=$4
					AND (lease_until IS NOT NULL)=$4 FROM cmp_operation_tasks WHERE id=$1`, id, status, attempts, leased).Scan(&match)
				if err != nil || !match {
					t.Fatalf("任务 %s 未保持预期状态 %s、尝试次数 %d、租约 %t，错误 %v", id, status, attempts, leased, err)
				}
			}
			assertTask("locked-expiry-1", "queued", 0, false)
			assertTask("lost-lease-1", "expired", 1, false)
			assertTask("active-lease-1", "leased", 1, true)
			if scenario.otherAction != "" {
				assertTask("other-pool-expiry-1", "queued", 0, false)
			}
			if err := lock.Rollback(); err != nil {
				t.Fatal(err)
			}
			if tasks, err := reserve("expiry-retry"); err != nil || len(tasks) != 0 {
				t.Fatalf("释放过期行锁后领取到异常任务，任务数 %d，错误 %v", len(tasks), err)
			}
			assertTask("locked-expiry-1", "expired", 0, false)
		})
	}
}
