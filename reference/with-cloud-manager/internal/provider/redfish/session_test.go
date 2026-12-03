package redfish

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestRedfishSessionAuthentication(t *testing.T) {
	const id = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
	const sessions = "/redfish/v1/SessionService/Sessions"
	const resource = sessions + "/1"
	const systems = "/redfish/v1/Systems"
	const password = "fixture-password"
	const token = "fixture-token"
	var foreignCalls atomic.Int32
	foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		foreignCalls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer foreign.Close()
	for _, tc := range []struct {
		name, collection, location, value string
		loginStatus                       int
		wrongUUID, denyLogin, duplicate   bool
		want                              provider.FailureKind
		wantLogin                         int32
	}{
		{name: "session lifecycle", wantLogin: 1},
		{name: "foreign collection", collection: foreign.URL + sessions, want: provider.InvalidResponse},
		{name: "foreign location", location: foreign.URL + resource, want: provider.InvalidResponse, wantLogin: 1},
		{name: "non-session deletion target", location: systems + "/one", want: provider.InvalidResponse, wantLogin: 1},
		{name: "nested deletion target", location: resource + "/other", want: provider.InvalidResponse, wantLogin: 1},
		{name: "duplicate tokens", duplicate: true, want: provider.InvalidResponse, wantLogin: 1},
		{name: "malformed token", value: "ambiguous, token", want: provider.InvalidResponse, wantLogin: 1},
		{name: "login redirect", loginStatus: http.StatusTemporaryRedirect, location: foreign.URL + sessions, want: provider.InvalidResponse, wantLogin: 1},
		{name: "login forbidden", loginStatus: http.StatusForbidden, want: provider.Unauthorized, wantLogin: 1},
		{name: "login throttled", loginStatus: http.StatusTooManyRequests, want: provider.Throttled, wantLogin: 1},
		{name: "wrong service identity", wrongUUID: true, want: provider.Unauthorized},
		{name: "login budget denied", denyLogin: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logins, logouts, reads atomic.Int32
			fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					t.Error("session mode sent Basic credentials")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case rootPath:
					identity := id
					if tc.wrongUUID {
						identity = "0fea9bd0-98bf-49a1-ad93-a98567937e16"
					}
					collection := tc.collection
					if collection == "" {
						collection = sessions
					}
					if r.Header.Get(tokenHeader) != "" {
						t.Error("service identity request sent a token")
					}
					_, _ = w.Write([]byte(`{"UUID":"` + identity + `","Systems":{"@odata.id":"` + systems +
						`"},"Links":{"Sessions":{"@odata.id":"` + collection + `"}}}`))
				case sessions:
					logins.Add(1)
					var body map[string]string
					if r.Method != http.MethodPost || r.Header.Get(tokenHeader) != "" || json.NewDecoder(r.Body).Decode(&body) != nil ||
						body["UserName"] != "reader" || body["Password"] != password || len(body) != 2 {
						t.Error("incorrect session login")
					}
					location := tc.location
					if location == "" {
						location = "https://" + r.Host + resource
					}
					value := tc.value
					if value == "" {
						value = token
					}
					w.Header().Set(tokenHeader, value)
					if tc.duplicate {
						w.Header().Add(tokenHeader, value)
					}
					w.Header().Set("Location", location)
					w.Header().Set("Retry-After", "20")
					status := tc.loginStatus
					if status == 0 {
						status = http.StatusCreated
					}
					w.WriteHeader(status)
				case systems:
					reads.Add(1)
					if r.Method != http.MethodGet || r.Header.Get(tokenHeader) != token {
						t.Error("incorrect session authentication on inventory")
					}
					_, _ = w.Write([]byte(`{"Members@odata.count":0,"Members":[]}`))
				case resource:
					logouts.Add(1)
					if r.Method != http.MethodDelete || r.Header.Get(tokenHeader) != token {
						t.Error("incorrect session logout")
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Error("unexpected Redfish request")
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer fixture.Close()
			cfg := Config{Endpoint: fixture.URL, UUID: id, Site: "lab", User: "reader", Password: password, AuthMode: sessionAuth}
			var identities, observations int
			budgetDenied := errors.New("identity budget denied")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client, err := ConnectWithReadBudget(ctx, cfg, fixture.Client().Transport, func(_ context.Context, identity bool) error {
				if identity {
					identities++
					if identities == 2 && tc.denyLogin {
						return budgetDenied
					}
				} else {
					observations++
				}
				return nil
			})
			if logins.Load() != tc.wantLogin || foreignCalls.Load() != 0 {
				t.Fatalf("unexpected credential destinations: BMC=%d foreign=%d", logins.Load(), foreignCalls.Load())
			}
			if tc.want != "" || tc.denyLogin {
				if client != nil || logouts.Load() != 0 || reads.Load() != 0 ||
					(tc.denyLogin && !errors.Is(err, budgetDenied)) || (!tc.denyLogin && !provider.IsFailure(err, tc.want)) ||
					err == nil || strings.Contains(err.Error(), password) || strings.Contains(err.Error(), token) {
					t.Fatalf("unexpected failed login outcome: kind=%q, client=%t", tc.want, client != nil)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			scope := provider.Scope{Provider: provider.Redfish, RemoteIdentity: cfg.Identity(), Region: cfg.Site, Kind: provider.BareMetal}
			if _, err := client.Discover(ctx, scope, ""); err != nil {
				t.Fatal(err)
			}
			cancel()
			for range 2 {
				if err := client.Close(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if logouts.Load() != 1 || reads.Load() != 1 || identities != 2 || observations != 1 {
				t.Fatalf("incorrect request lifecycle: logout=%d reads=%d identity budget=%d observation budget=%d",
					logouts.Load(), reads.Load(), identities, observations)
			}
		})
	}
}
