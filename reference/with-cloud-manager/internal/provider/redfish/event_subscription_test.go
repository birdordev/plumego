package redfish

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestSubscriptionLinksStayOnVerifiedBMC(t *testing.T) {
	const service = "/redfish/v1/EventService"
	const collection = service + "/Subscriptions"
	const member = collection + "/fixture"
	var foreignCalls atomic.Int32
	foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		foreignCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer foreign.Close()
	for _, tc := range []struct {
		name, event, subscriptions, member, location string
	}{
		{name: "foreign event service", event: foreign.URL + service},
		{name: "foreign collection", subscriptions: foreign.URL + collection},
		{name: "foreign member", member: foreign.URL + member},
		{name: "different collection", member: service + "/Other/fixture"},
		{name: "foreign location after create", location: foreign.URL + member},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bmc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var doc map[string]any
				switch r.URL.Path {
				case rootPath:
					event := service
					if tc.event != "" {
						event = tc.event
					}
					doc = map[string]any{"UUID": "1b652a50-b5fb-4cb5-8a11-3f569581da8e", "Systems": map[string]string{"@odata.id": rootPath + "Systems"},
						"EventService": map[string]string{"@odata.id": event}}
				case service:
					uri := collection
					if tc.subscriptions != "" {
						uri = tc.subscriptions
					}
					doc = map[string]any{"@odata.id": service, "Subscriptions": map[string]string{"@odata.id": uri}}
				case collection:
					if r.Method == http.MethodPost {
						w.Header().Set("Location", tc.location)
						w.WriteHeader(http.StatusCreated)
						return
					}
					doc = map[string]any{"Members@odata.count": 1, "Members": []map[string]string{{"@odata.id": tc.member}}}
				default:
					t.Error("a subscription method requested an unverified path")
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if err := json.NewEncoder(w).Encode(doc); err != nil {
					t.Error(err)
				}
			}))
			defer bmc.Close()
			ctx := t.Context()
			c, err := Connect(ctx, Config{Endpoint: bmc.URL, UUID: "1b652a50-b5fb-4cb5-8a11-3f569581da8e", Site: "lab",
				User: "fixture", Password: "fixture", AllowEventSubscriptions: true}, bmc.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := c.Close(ctx); err != nil {
					t.Error(err)
				}
			}()
			client, err := c.EventSubscriptions(ctx)
			want := provider.InvalidResponse
			switch {
			case tc.member != "" && err == nil:
				_, err = client.Find(ctx, "https://manager.test/events")
			case tc.location != "" && err == nil:
				create, prepareErr := client.PrepareCreate("https://manager.test/events", "fixture-event-token")
				if prepareErr != nil {
					t.Fatal(prepareErr)
				}
				if _, err := create(ctx, nil); !errors.Is(err, ErrSubscriptionNotSent) {
					t.Fatalf("subscription creation accepted a missing dispatch check: %v", err)
				}
				want = provider.OutcomeUnknown
				_, err = create(ctx, func(context.Context) error { return nil })
			}
			if !provider.IsFailure(err, want) || foreignCalls.Load() != 0 {
				t.Fatalf("unsafe URI did not fail closed: %v, foreign calls=%d", err, foreignCalls.Load())
			}
		})
	}
}
