package cloudtest

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/internal/controller"
)

func verifyRedfishEventDuringScan(t *testing.T, db *sql.DB, app http.Handler, path, principal, recordStart string, execute controller.Execute) {
	t.Helper()
	tlsAPI := httptest.NewTLSServer(app)
	defer tlsAPI.Close()
	post := func(eventID string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, tlsAPI.URL+path,
			strings.NewReader(`{"Events":[`+recordStart+eventID+`"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+inventoryEventBridgeToken)
		req.Header.Set("Content-Type", "application/json")
		response, err := tlsAPI.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("event receiver rejected TLS callback: %d", response.StatusCode)
		}
	}

	claimed := make(chan int64)
	proceed := make(chan struct{}, 1)
	stop, wait := runManagedSchedule(t, db, func(ctx context.Context, task controller.Task) (controller.Publish, error) {
		select {
		case claimed <- task.Lease.Fence:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case <-proceed:
			return execute(ctx, task)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	defer wait()
	defer stop()
	post("wake-second-scan")
	firstFence := awaitManagedSchedule(t, claimed)
	post("arrived-after-claim")
	proceed <- struct{}{}
	nextFence := awaitManagedSchedule(t, claimed)
	if nextFence <= firstFence {
		t.Fatalf("event received under a lease did not queue a later claim: %d <= %d", nextFence, firstFence)
	}
	if _, err := verifyRedfishDelivery(t, db, freshnessToken, "bmc", principal, "arrived-after-claim"); !errors.Is(err, controller.ErrRedfishDeliveryPending) {
		t.Fatalf("scan leased before delivery was used as evidence: %v", err)
	}
	proceed <- struct{}{}
	pitrWait(t, "post-delivery inventory evidence", func(ctx context.Context) (bool, error) {
		var ready bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_redfish_scheduled_scan_evidence WHERE schedule_fence=$1)`, nextFence).Scan(&ready)
		return ready, err
	})
	got, err := verifyRedfishDelivery(t, db, freshnessToken, "bmc", principal, "arrived-after-claim")
	if err != nil || got.ReceiptFence != firstFence || got.ScanFence != nextFence || got.ScanGeneration < 3 ||
		got.ScanStartedAt.Before(got.AcceptedAt) || got.ScanCompletedAt.Before(got.ScanStartedAt) {
		t.Fatalf("event delivery did not bind its receipt to the following scan: %+v %v", got, err)
	}
}
