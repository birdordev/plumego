package cloudtest

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func verifyScheduledInventoryScanLogs(t *testing.T, db *sql.DB, key inventory.Key, vendor, ref, path string, transport http.RoundTripper,
	interrupted, denied, throttled *atomic.Bool, private []string,
) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	outcomes := []struct {
		flag            *atomic.Bool
		outcome, reason string
		httpStatus      int
		reset           bool
	}{
		{interrupted, "failure", string(provider.Transient), http.StatusBadGateway, false},
		{denied, "failure", string(provider.Unauthorized), 0, true},
		{throttled, "throttled", string(provider.Throttled), http.StatusTooManyRequests, false},
	}
	pitrExec(t, db, `DELETE FROM cmp_inventory_read_budgets WHERE (tenant_id,account_id)=($1,$2)`, key.Tenant, key.Account)
	var logs bytes.Buffer
	var claims []controller.DispatchObservation
	execute := cloud.InventoryScheduleExecutorWithScanObserver(db, map[string]string{ref: path}, transport, cloud.InventoryScanLogger(&logs))
	done := make(chan error, 1)
	store := controller.NewStore(db).WithDispatchObserver(func(claim controller.DispatchObservation) {
		claims = append(claims, claim)
	})
	go func() { done <- store.Run(ctx, execute) }()
	finish := sync.OnceFunc(func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	defer finish()
	run := func(want string) {
		t.Helper()
		var fence int64
		if err := db.QueryRowContext(ctx, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp()
			WHERE (tenant_id,account_id,region,kind)=($1,$2,$3,$4) RETURNING fence`,
			key.Tenant, key.Account, key.Region, key.Kind).Scan(&fence); err != nil {
			t.Fatal(err)
		}
		pitrWait(t, "inventory observation and schedule result", func(ctx context.Context) (bool, error) {
			var finished bool
			err := db.QueryRowContext(ctx, `SELECT fence>$5 AND lease_until IS NULL AND COALESCE(last_outcome=$6,false)
				FROM cmp_inventory_schedules WHERE (tenant_id,account_id,region,kind)=($1,$2,$3,$4)`,
				key.Tenant, key.Account, key.Region, key.Kind, fence, want).Scan(&finished)
			return finished, err
		})
	}
	var completions []time.Time
	for _, item := range outcomes {
		item.flag.Store(true)
		run(item.outcome)
		if item.flag.Load() {
			t.Fatalf("expected provider fixture failure was not reached: %s", item.reason)
		}
		// 已验证限流效果的测试单独覆盖退避。在本用例中推进夹具时间窗。
		pitrExec(t, db, `UPDATE cmp_inventory_account_dispatch SET cooldown_until=NULL
			WHERE (tenant_id,account_id)=($1,$2)`, key.Tenant, key.Account)
		run("success")
		var completedAt time.Time
		if err := db.QueryRowContext(ctx, `SELECT completed_at FROM cmp_inventory_scopes WHERE (tenant_id,account_id,region,kind)=($1,$2,$3,$4)`,
			key.Tenant, key.Account, key.Region, key.Kind).Scan(&completedAt); err != nil {
			t.Fatal(err)
		}
		completions = append(completions, completedAt)
	}
	finish()
	for _, value := range private {
		if bytes.Contains(logs.Bytes(), []byte(value)) {
			t.Fatal("scan observation disclosed provider request data")
		}
	}
	assertInventoryScanObservationPairs(t, logs.Bytes(), key, vendor, claims, completions, func(i int) (string, int, bool) {
		item := outcomes[i]
		return item.reason, item.httpStatus, item.reset
	})
}

func assertInventoryScanObservationPairs(t *testing.T, raw []byte, key inventory.Key, vendor string,
	claims []controller.DispatchObservation, completions []time.Time, expected func(int) (string, int, bool),
) {
	t.Helper()
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	events := make([]inventory.ScanObservation, 0, 6)
	for scanner.Scan() {
		var entry struct {
			Message string                    `json:"msg"`
			Version int                       `json:"schema_version"`
			Scan    inventory.ScanObservation `json:"scan"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil || entry.Message != inventory.InventoryScanObservationEvent || entry.Version != 1 {
			t.Fatal("invalid structured inventory scan observation")
		}
		e := entry.Scan
		if e.Tenant != key.Tenant || e.Account != key.Account || e.Region != key.Region || e.Kind != key.Kind || e.Provider != vendor ||
			e.ScopeID < 1 || e.Fence < 1 || e.CredentialRevision < 1 || e.ObservedAt.IsZero() {
			t.Fatalf("incorrect inventory scan binding: %+v", e)
		}
		events = append(events, e)
	}
	if err := scanner.Err(); err != nil || len(events) != 6 || len(claims) != 6 || len(completions) != 3 {
		t.Fatalf("expected 3 inventory fault and recovery pairs, got %d scan records, %d claims and %d completions: %v",
			len(events), len(claims), len(completions), err)
	}
	for i := 0; i < 3; i++ {
		bad, recovered := events[2*i], events[2*i+1]
		want, status, reset := expected(i)
		if bad.Publication != nil || bad.Outcome != want || !bad.Continuation || bad.CheckpointReset != reset || (status != 0 && bad.HTTPStatus != status) ||
			recovered.Outcome != inventory.ScanCompleted || !recovered.ObservedAt.After(bad.ObservedAt) || recovered.Fence <= bad.Fence ||
			recovered.ScopeID != bad.ScopeID || (reset && recovered.Generation != bad.Generation+1) || (!reset && recovered.Generation != bad.Generation) {
			t.Fatalf("invalid inventory recovery pair: failed=%+v recovered=%+v", bad, recovered)
		}
		if i > 0 {
			previous := events[2*i-1]
			if bad.Generation <= previous.Generation || bad.Fence <= previous.Fence || bad.CredentialRevision < previous.CredentialRevision {
				t.Fatalf("next fault reused a completed inventory scan: previous=%+v failed=%+v", previous, bad)
			}
		}
		publication, claim := recovered.Publication, claims[2*i+1]
		if publication == nil || publication.ScheduleID != claim.ScheduleID || publication.ScheduleFence != claim.Fence ||
			recovered.CredentialRevision != claim.CredentialRevision || !publication.CompletedAt.Equal(completions[i]) ||
			!publication.CompletedAt.After(bad.ObservedAt) || publication.CompletedAt.Before(claim.ClaimedAt) ||
			recovered.ObservedAt.Before(publication.CompletedAt) {
			t.Fatalf("publication was not tied to the committed scope and scheduled claim: %+v", publication)
		}
	}
}
