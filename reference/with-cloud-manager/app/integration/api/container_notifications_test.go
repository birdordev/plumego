package apitest

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/delivery"
)

func watchPodmanNotifications(t *testing.T, db *sql.DB, send diagnosticSend) func() {
	t.Helper()
	const group = "podman-responders"
	send("PUT", "/v1/tenants/tenant/projects/project/alert-notification-groups/"+group, "admin", `{"after":0,"enabled":true,"rules":["podman_container_unhealthy"]}`, 200, nil)
	hook, rejectHook, web, secret := failedAlertWebhook(t)
	mail, rejectMail, inbox := failedAlertSMTP(t)
	rejectHook.Store(false)
	rejectMail.Store(false)
	store := delivery.NewStore(db)
	var targets []delivery.Destination
	for _, cfg := range []delivery.Config{
		{ID: "podman-hook", Tenant: "tenant", Project: "project", IncludeAlerts: true, AlertGroup: group, Endpoint: hook.URL + "/events", Secret: secret},
		{ID: "podman-mail", Tenant: "tenant", Project: "project", IncludeAlerts: true, AlertGroup: group, SMTP: &mail},
	} {
		target, err := delivery.NewDestination(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Register(t.Context(), target); err != nil {
			t.Fatal(err)
		}
		targets = append(targets, target)
	}
	publisher, err := delivery.NewPublisher(t.Context(), store, targets, hook.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(ctx, delivery.PublisherLive) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return func() {
		t.Helper()
		var alertID, openedID string
		for _, stage := range []struct{ topic, reason, detail string }{
			{"project.alert.opened", "", "Trigger: Container unhealthy"},
			{"project.alert.resolved", "aligned", "Resolution: The latest observation"},
		} {
			waitDeliveryRows(t, db, "delivered_at", stage.topic, 2, "podman-hook", "podman-mail")
			var event capturedAlertDelivery
			select {
			case event = <-web:
			case <-time.After(time.Second):
				t.Fatal("missing signed event")
			}
			if event.Rule != "podman_container_unhealthy" || event.EventType != stage.topic || event.ResolutionReason != stage.reason || event.AlertID == "" || event.ID == "" || event.ID == openedID || alertID != "" && alertID != event.AlertID {
				t.Fatal("unexpected container notification identity or sequence")
			}
			alertID, openedID = event.AlertID, event.ID
			select {
			case body := <-inbox:
				for _, want := range []string{"Message-ID: <" + event.ID + "@cloud-manager.invalid>", "Alert: " + event.AlertID, "Rule: " + event.Rule, stage.detail} {
					if !strings.Contains(body, want) {
						t.Fatal("mail and signed event did not match")
					}
				}
				if strings.Contains(body, "mac/") {
					t.Fatal("raw connector subject leaked into mail")
				}
			case <-time.After(time.Second):
				t.Fatal("missing TLS mail")
			}
		}
		if len(inbox) != 0 || len(web) != 0 {
			t.Fatal("duplicate notification")
		}
		t.Log("verified signed HTTPS and TLS SMTP opening and resolution")
	}
}
