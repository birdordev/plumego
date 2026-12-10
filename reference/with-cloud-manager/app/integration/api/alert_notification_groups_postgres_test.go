package apitest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/delivery"
)

func assertAlertNotificationGroups(t *testing.T, db *sql.DB, send func(string, string, string, string, int, any) string) {
	t.Helper()
	const path = "/v1/tenants/tenant/projects/project/alert-notification-groups"
	const group = "traffic-responders"
	const payload = `{"after":0,"enabled":true,"rules":["website_traffic_threshold"]}`
	var saved alerts.NotificationGroup
	send("GET", path, "viewer", "", 403, nil)
	send("PUT", path+"/"+group, "outsider", payload, 403, nil)
	send("PUT", path+"/"+group, "admin", `{"after":0,"enabled":true,"rules":["*","website_traffic_threshold"]}`, 400, nil)
	send("PUT", path+"/"+group, "admin", payload, 200, &saved)
	if saved.Revision != 1 || !saved.Enabled || saved.ID != group {
		t.Fatalf("unexpected routing group: %+v", saved)
	}
	send("PUT", path+"/"+group, "admin", payload, 409, nil)
	var groups alerts.NotificationGroups
	send("GET", path, "admin", "", 200, &groups)
	if len(groups.Items) != 1 || len(groups.Items[0].Rules) != 1 || groups.Items[0].Rules[0] != "website_traffic_threshold" {
		t.Fatalf("group list mismatch: %+v", groups)
	}
	send("GET", "/v1/tenants/tenant/projects/other/alert-notification-groups", "admin", "", 200, &groups)
	if len(groups.Items) != 0 {
		t.Fatalf("groups crossed project boundary: %+v", groups)
	}

	register := func(cfg delivery.Config, expectBindingError bool) delivery.Destination {
		t.Helper()
		dest, err := delivery.NewDestination(cfg)
		if err != nil {
			t.Fatal(err)
		}
		err = delivery.NewStore(db).Register(t.Context(), dest)
		if expectBindingError && !errors.Is(err, delivery.ErrBinding) || !expectBindingError && err != nil {
			t.Fatalf("unexpected destination registration outcome: %v", err)
		}
		return dest
	}
	secret := strings.Repeat("fixture-", 6)
	receiver := newGroupedAlertWebhook(t, secret)
	defer receiver.Close()
	hook := delivery.Config{ID: "group-hook", Tenant: "tenant", Project: "project", Endpoint: receiver.URL + "/events",
		Secret: secret, IncludeAlerts: true, AlertGroup: group}
	mail := delivery.Config{ID: "group-mail", Tenant: "tenant", Project: "project", IncludeAlerts: true, AlertGroup: group,
		SMTP: &delivery.SMTPConfig{Address: "127.0.0.1:24650", TLSMode: "implicit", From: "site@example.invalid", To: []string{"ops@example.invalid"}}}
	if address := os.Getenv("CMP_TEST_SMTP_ADDRESS"); address != "" {
		mail.SMTP.Address = address
		mail.SMTP.CAFile = os.Getenv("CMP_TEST_SMTP_CA")
	}
	destinations := []delivery.Destination{register(hook, false)}
	mailDestination := register(mail, false)
	if mail.SMTP.CAFile != "" {
		destinations = append(destinations, mailDestination)
	}
	send("GET", path, "admin", "", 200, &groups)
	if len(groups.Items) != 1 || groups.Items[0].ActiveReceivers != 2 {
		t.Fatalf("wrong receiver count: %+v", groups)
	}
	foreign := hook
	foreign.ID, foreign.Project = "group-disabled-mismatch", "other"
	register(foreign, true)
	legacy := hook
	legacy.ID, legacy.AlertGroup = "group-legacy", ""
	register(legacy, false)
	legacy.ID = hook.ID
	register(legacy, true)
	assertNotificationGroupEvents(t, db, path+"/"+group, send)
	assertNotificationGroupDelivery(t, db, destinations, receiver.Client())
}

func assertNotificationGroupEvents(t *testing.T, db *sql.DB, path string, send func(string, string, string, string, int, any) string) {
	t.Helper()
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
		VALUES ('tenant','project','website_traffic_threshold','group-fixture/website/server_error_rate','website-traffic','','','server_error_rate'),
		       ('tenant','project','operation_delayed','group-fixture/operation','instance','','','applying');`)
	send("PUT", path, "admin", `{"after":1,"enabled":false,"rules":["operation_delayed"]}`, 200, nil)
	exec(`UPDATE cmp_project_alerts SET revision=revision+1,resolved_at=statement_timestamp(),
		resolution_reason=CASE WHEN rule='website_traffic_threshold' THEN 'aligned' ELSE NULL END
		WHERE (tenant_id,project_id)=('tenant','project') AND subject_id LIKE 'group-fixture/%';
		INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
		VALUES ('tenant','project','operation_delayed','group-fixture/disabled','instance','','','applying');`)
	for _, sink := range []string{"group-hook", "group-mail", "group-legacy"} {
		var opened, resolved, unintended int
		err := db.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),
			count(*) FILTER (WHERE event_type='project.alert.resolved'),
			count(*) FILTER (WHERE a.rule<>'website_traffic_threshold')
			FROM cmp_operation_event_outbox o JOIN cmp_project_alerts a USING(alert_id)
			WHERE o.sink_id=$1 AND a.subject_id LIKE 'group-fixture/%'`, sink).Scan(&opened, &resolved, &unintended)
		if err != nil {
			t.Fatal(err)
		}
		if sink == "group-legacy" {
			if opened != 3 || resolved != 2 || unintended != 3 {
				t.Fatalf("legacy delivery changed: opened=%d resolved=%d other=%d", opened, resolved, unintended)
			}
		} else if opened != 1 || resolved != 1 || unintended != 0 {
			t.Fatalf("group delivered wrong events: %s opened=%d resolved=%d other=%d", sink, opened, resolved, unintended)
		}
	}
}

func newGroupedAlertWebhook(t *testing.T, secret string) *httptest.Server {
	t.Helper()
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(secret), Header: "X-Webhook-Signature", Prefix: "v1=",
			SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		var event struct {
			Rule string `json:"rule"`
			Type string `json:"type"`
		}
		if err != nil || json.Unmarshal(signed.Body, &event) != nil || event.Rule != "website_traffic_threshold" ||
			(event.Type != "project.alert.opened" && event.Type != "project.alert.resolved") ||
			r.Header.Get("X-Webhook-Id") != "group-hook" || r.Header.Get("X-Webhook-Event") != event.Type {
			t.Error("unexpected grouped notification signature or content")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}

func assertNotificationGroupDelivery(t *testing.T, db *sql.DB, destinations []delivery.Destination, client *http.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	publisher, err := delivery.NewPublisher(ctx, delivery.NewStore(db), destinations, client)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- publisher.RunLane(ctx, delivery.PublisherLive) }()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		var delivered int
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_operation_event_outbox
			WHERE sink_id IN ('group-hook','group-mail') AND delivered_at IS NOT NULL AND attempts=1`).Scan(&delivered)
		if err != nil {
			t.Fatal(err)
		}
		if delivered == 2*len(destinations) {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("notification publisher exited early: %v", err)
		case <-ctx.Done():
			t.Fatalf("expected %d grouped deliveries, observed %d", 2*len(destinations), delivered)
		case <-ticker.C:
		}
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}
