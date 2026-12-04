package cloudtest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/delivery"
)

type redfishStorageReceipt struct {
	ID, Type, Rule, Tenant, Project string
	AlertID                         string `json:"alert_id"`
	AssetID                         string `json:"asset_id"`
	SourceStatus                    string `json:"source_status"`
	ResolutionReason                string `json:"resolution_reason"`
	Revision                        int64
	bodyHash                        [32]byte
	retry                           bool
}

func startRedfishStorageAlertReceiver(t *testing.T, db *sql.DB) <-chan redfishStorageReceipt {
	t.Helper()
	const secret = "fixture-redfish-storage-alert-signing-key"
	const id = "rack-storage-alerts"
	received := make(chan redfishStorageReceipt, 16)
	var rejectOnce atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verified, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(secret), Header: "X-Webhook-Signature",
			Prefix: "v1=", SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		var receipt redfishStorageReceipt
		if err != nil || json.Unmarshal(verified.Body, &receipt) != nil || r.Method != http.MethodPost ||
			r.Header.Get("X-Webhook-Id") != id || receipt.ID == "" || receipt.ID != r.Header.Get("X-Webhook-Delivery") ||
			receipt.Type != r.Header.Get("X-Webhook-Event") || receipt.Tenant != "lab" || receipt.Project != "compute" {
			t.Error("storage Webhook failed signature or project binding validation")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if receipt.Rule != redfishStorageAlertRule {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if receipt.AssetID != powerSystem || strings.Contains(string(verified.Body), "fixture-private-drive-serial") {
			t.Error("storage Webhook asset binding or redaction failed")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		receipt.bodyHash = sha256.Sum256(verified.Body)
		receipt.retry = rejectOnce.CompareAndSwap(false, true)
		select {
		case received <- receipt:
		default:
			t.Error("unexpected extra storage notifications")
		}
		if receipt.retry {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	destination, err := delivery.NewDestination(delivery.Config{ID: id, Tenant: "lab", Project: "compute", Endpoint: server.URL,
		Secret: secret, IncludeAlerts: true})
	if err != nil {
		t.Fatal(err)
	}
	store := delivery.NewStore(db)
	if err := store.Register(t.Context(), destination); err != nil {
		t.Fatal(err)
	}
	publisher, err := delivery.NewPublisher(t.Context(), store, []delivery.Destination{destination}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	go func() { stopped <- publisher.RunLane(ctx, delivery.PublisherLive) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("storage alert publisher did not stop")
		}
	})
	return received
}

func verifyRedfishStorageAlertDeliveries(t *testing.T, db *sql.DB, events <-chan redfishStorageReceipt, closed []alerts.Alert) {
	t.Helper()
	if len(closed) != 5 {
		t.Fatalf("expected five distinct storage alarm lifecycles, got %d", len(closed))
	}
	expected := make(map[string]alerts.Alert, len(closed))
	for _, item := range closed {
		expected[item.ID] = item
	}
	seen := make(map[[2]string]bool)
	var rejected redfishStorageReceipt
	timer := time.NewTimer(25 * time.Second)
	defer timer.Stop()
	for len(seen) < 2*len(closed) {
		select {
		case receipt := <-events:
			if receipt.retry {
				rejected = receipt
				continue
			}
			key := [2]string{receipt.AlertID, receipt.Type}
			alert, ok := expected[receipt.AlertID]
			if !ok || seen[key] || alert.SourceStatus != receipt.SourceStatus {
				t.Fatalf("unexpected storage alert delivery: %+v", receipt)
			}
			switch receipt.Type {
			case "project.alert.opened":
				if receipt.Revision != 1 || receipt.ResolutionReason != "" {
					t.Fatal("invalid opening notification")
				}
			case "project.alert.resolved":
				if receipt.Revision != alert.Revision || receipt.ResolutionReason != alert.ResolutionReason {
					t.Fatal("storage notification did not preserve the resolution")
				}
			default:
				t.Fatal("unexpected storage event type")
			}
			if receipt.ID == rejected.ID && receipt.bodyHash != rejected.bodyHash {
				t.Fatal("storage notification retry changed the payload")
			}
			seen[key] = true
		case <-timer.C:
			t.Fatalf("received %d successful storage notifications", len(seen))
		}
	}
	pitrWait(t, "delivered storage alerts and one retry", func(ctx context.Context) (bool, error) {
		var count, attempts, retried int
		err := db.QueryRowContext(ctx, `SELECT count(*),COALESCE(sum(attempts),0),
			count(*) FILTER (WHERE public_id::text=$1 AND attempts=2)
			FROM cmp_operation_event_outbox WHERE sink_id='rack-storage-alerts' AND delivered_at IS NOT NULL
			  AND convert_from(body,'UTF8')::jsonb->>'rule'=$2`, rejected.ID, redfishStorageAlertRule).Scan(&count, &attempts, &retried)
		return count == len(seen) && attempts == count+1 && retried == 1, err
	})
}
