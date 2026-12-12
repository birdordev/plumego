package cloudtest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/delivery"
)

type liveNodeAlertDelivery struct {
	ID, Type, Rule, Tenant, Project, Account, Region string
	AlertID                                          string    `json:"alert_id"`
	SubjectID                                        string    `json:"subject_id"`
	AssetID                                          string    `json:"asset_id"`
	SourceStatus                                     string    `json:"source_status"`
	ResolutionReason                                 string    `json:"resolution_reason"`
	SchemaVersion                                    int       `json:"schema_version"`
	Revision                                         int64     `json:"revision"`
	PayloadSHA256                                    [32]byte  `json:"-"`
	ReceivedAt                                       time.Time `json:"-"`
}

func startLiveNodeAlertReceiver(t *testing.T, db *sql.DB) (delivery.Config, <-chan liveNodeAlertDelivery) {
	t.Helper()
	const key = "isolated-live-node-alert-receiver-fixture"
	const destination = "live-site-alerts"
	received := make(chan liveNodeAlertDelivery, 3)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(key), Header: "X-Webhook-Signature", Prefix: "v1=",
			SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		var event liveNodeAlertDelivery
		if err != nil || json.Unmarshal(signed.Body, &event) != nil || r.Method != http.MethodPost ||
			r.Header.Get("X-Webhook-Id") != destination || event.ID == "" || event.ID != r.Header.Get("X-Webhook-Delivery") ||
			event.Type != r.Header.Get("X-Webhook-Event") || event.SchemaVersion != 1 ||
			event.Tenant != "tenant" || event.Project != "finance" ||
			(event.Rule != alerts.KubernetesNodeNotReadyRule && event.Rule != alerts.KubernetesNodeConditionRule) {
			t.Error("live node notification did not match the signed project contract")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if event.Rule == alerts.KubernetesNodeConditionRule {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		event.PayloadSHA256 = sha256.Sum256(signed.Body)
		event.ReceivedAt = time.Now().UTC()
		select {
		case received <- event:
		default:
			t.Error("unexpected duplicate live node notification")
		}
		if requests.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	config := delivery.Config{ID: destination, Tenant: "tenant", Project: "finance",
		Endpoint: server.URL + "/events", Secret: key, IncludeAlerts: true}
	dest, err := delivery.NewDestination(config)
	if err != nil {
		t.Fatal(err)
	}
	store := delivery.NewStore(db)
	if err := store.Register(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	publisher, err := delivery.NewPublisher(t.Context(), store, []delivery.Destination{dest}, server.Client())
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
			t.Error("live alert publisher did not stop")
		}
	})
	return config, received
}

func waitLiveNodeAlertDelivery(t *testing.T, received <-chan liveNodeAlertDelivery, alert alerts.Alert, eventType, reason string) liveNodeAlertDelivery {
	t.Helper()
	select {
	case event := <-received:
		if event.Type != eventType || event.AlertID != alert.ID || event.SubjectID != alert.SubjectID ||
			event.AssetID != alert.AssetID || event.Account != alert.Account || event.Region != alert.Region ||
			event.SourceStatus != "not_ready" || event.Revision != alert.Revision || event.ResolutionReason != reason {
			t.Fatal("signed node alert did not match the live ledger")
		}
		return event
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for %s", eventType)
		return liveNodeAlertDelivery{}
	}
}

func verifyLiveNodeAlertSettled(t *testing.T, db *sql.DB, alertID string) {
	t.Helper()
	pitrWait(t, "one delivered opening with retry and one delivered resolution", func(ctx context.Context) (bool, error) {
		var count, opened, resolved int
		err := db.QueryRowContext(ctx, `SELECT count(*),
			count(*) FILTER (WHERE event_type='project.alert.opened' AND attempts=2 AND delivered_at IS NOT NULL),
			count(*) FILTER (WHERE event_type='project.alert.resolved' AND attempts=1 AND delivered_at IS NOT NULL)
			FROM cmp_operation_event_outbox WHERE alert_id=$1::uuid`, alertID).Scan(&count, &opened, &resolved)
		return count == 2 && opened == 1 && resolved == 1, err
	})
}
