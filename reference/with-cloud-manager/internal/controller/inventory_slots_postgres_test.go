package controller

import (
	"context"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInventoryReservesSlotForLaterTenant(t *testing.T) {
	db, store := prepareDispatchFixture(t, 50, 50)
	dispatchExec(t, db, `UPDATE cmp_inventory_schedules SET enabled=false WHERE tenant_id='second'`)
	started := make(chan Task, 8)
	hotRelease := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunInventory(ctx, func(ctx context.Context, task Task) (Publish, error) {
			started <- task
			if task.Key.Tenant == "second" {
				return nil, nil
			}
			select {
			case <-hotRelease:
				return nil, &provider.Failure{Kind: provider.Transient}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("盘点控制器退出失败 %v", err)
			}
		case <-time.After(8 * time.Second):
			t.Error("盘点控制器未退出")
		}
		var active int
		cleanup, end := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Second)
		defer end()
		if err := db.QueryRowContext(cleanup, `SELECT count(*) FROM cmp_inventory_account_dispatch
			WHERE lease_until IS NOT NULL`).Scan(&active); err != nil || active != 0 {
			t.Errorf("退出后残留普通盘点账号租约 %d，错误 %v", active, err)
		}
	})

	seen := make(map[string]bool, 4)
	for range 3 {
		task := waitInventorySlot(t, started)
		if task.Key.Tenant != "tenant" || seen[task.Key.Account] {
			t.Fatalf("前三个槽位未交给不同的热点账号 %+v", task.Key)
		}
		seen[task.Key.Account] = true
	}
	select {
	case extra := <-started:
		t.Fatalf("新租户到达前，热点租户已占满全部执行槽 %+v", extra.Key)
	case <-time.After(500 * time.Millisecond):
	}
	dispatchExec(t, db, `UPDATE cmp_inventory_schedules SET enabled=true WHERE schedule_id=(
		SELECT schedule_id FROM cmp_inventory_schedules WHERE tenant_id='second' ORDER BY next_at,schedule_id LIMIT 1)`)
	if task := waitInventorySlot(t, started); task.Key.Tenant != "second" {
		t.Fatalf("剩余执行槽未接纳新到达的租户 %+v", task.Key)
	}
	until := time.NewTimer(5 * time.Second)
	defer until.Stop()
	poll := time.NewTicker(25 * time.Millisecond)
	defer poll.Stop()
	for {
		var completed bool
		err := db.QueryRowContext(t.Context(), `SELECT EXISTS (SELECT FROM cmp_inventory_schedules
			WHERE tenant_id='second' AND last_outcome='success' AND lease_until IS NULL)`).Scan(&completed)
		if err != nil {
			t.Fatal(err)
		}
		if completed {
			break
		}
		select {
		case <-poll.C:
		case <-until.C:
			t.Fatal("三个热点盘点仍在阻塞时，后到租户未能完成盘点")
		}
	}
	select {
	case hotRelease <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("未能释放一个热点盘点执行槽")
	}
	if task := waitInventorySlot(t, started); task.Key.Tenant != "tenant" || seen[task.Key.Account] {
		t.Fatalf("释放槽位后未领取另一个热点账号 %+v", task.Key)
	}
	var failed int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_inventory_schedules
		WHERE tenant_id='tenant' AND last_outcome='failure' AND lease_until IS NULL`).Scan(&failed); err != nil || failed != 1 {
		t.Fatalf("预期一个失败的热点盘点已结算，实际 %d，错误 %v", failed, err)
	}
}

func waitInventorySlot(t *testing.T, started <-chan Task) Task {
	t.Helper()
	select {
	case task := <-started:
		return task
	case <-time.After(5 * time.Second):
		t.Fatal("等待普通盘点领取超时")
		return Task{}
	}
}
