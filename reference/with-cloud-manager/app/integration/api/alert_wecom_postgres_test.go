package apitest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

const chatFixtureKey = "00000000-0000-4000-a000-000000000001"
const alternateChatFixtureKey = "00000000-0000-4000-a000-000000000002"

type chatDeliveryFixture struct {
	channel     string
	host        string
	secret      string
	configure   func(*delivery.Config, string)
	readMessage func(*http.Request) (string, bool)
	replies     [3]string
	status      [3]int
	wrap        func(http.Handler) http.Handler
}

func TestAcceptanceWeComAlertDelivery(t *testing.T) {
	assertChatAlertDelivery(t, chatDeliveryFixture{
		channel:   "wecom",
		host:      "qyapi.weixin.qq.com",
		configure: func(cfg *delivery.Config, key string) { cfg.WeCom = &delivery.WeComConfig{Key: key} },
		readMessage: func(r *http.Request) (string, bool) {
			var body struct {
				Kind string `json:"msgtype"`
				Text struct{ Content string }
			}
			valid := r.URL.Path == "/cgi-bin/webhook/send" && r.URL.Query().Get("key") == chatFixtureKey &&
				json.NewDecoder(r.Body).Decode(&body) == nil && body.Kind == "text"
			return body.Text.Content, valid
		},
		replies: [3]string{"{\"errcode\":45009}", "{\"errcode\":93000,\"errmsg\":\"" + chatFixtureKey + "\"}", "{\"errcode\":0}"},
	})
}

func assertChatAlertDelivery(t *testing.T, fixture chatDeliveryFixture) {
	t.Helper()
	sink := fixture.channel + "-fixture"
	db, ctx := dbtest.Open(t), t.Context()
	if err := cloudapp.MigrateCloudManagerSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, actor, body string, want int, out any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tokens[actor])
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), chatFixtureKey) || fixture.secret != "" && strings.Contains(w.Body.String(), fixture.secret) {
			t.Fatal("chat credentials leaked in the project API")
		}
		if w.Code != want {
			t.Fatalf("unexpected response %d want %d: %s", w.Code, want, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	request("PUT", maintenanceProject+"/alert-notification-groups/responders", "admin",
		"{\"after\":0,\"enabled\":true,\"rules\":[\"operation_delayed\"]}", 200, nil)
	cfg := delivery.Config{ID: sink, Tenant: "tenant", Project: "project", IncludeAlerts: true, AlertGroup: "responders"}
	fixture.configure(&cfg, chatFixtureKey)
	dest, err := delivery.NewDestination(cfg)
	if err != nil {
		t.Fatal(err)
	}
	store := delivery.NewStore(db)
	if err := store.Register(ctx, dest); err != nil {
		t.Fatal(err)
	}
	bad := cfg
	bad.IncludeChangeTickets = true
	if _, err := delivery.NewDestination(bad); !errors.Is(err, delivery.ErrBinding) {
		t.Fatalf("accepted mixed profile: %v", err)
	}
	bad = cfg
	fixture.configure(&bad, alternateChatFixtureKey)
	changed, err := delivery.NewDestination(bad)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Register(ctx, changed); !errors.Is(err, delivery.ErrBinding) {
		t.Fatalf("changed binding accepted: %v", err)
	}
	var calls atomic.Int32
	messages := make(chan string, 6)
	var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text, valid := fixture.readMessage(r)
		if r.Method != http.MethodPost || !valid || strings.Contains(text, chatFixtureKey) ||
			fixture.secret != "" && strings.Contains(text, fixture.secret) || r.Header.Get("X-Webhook-Signature") != "" {
			t.Error("invalid chat fixture request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case messages <- text:
		default:
			t.Error("unexpected repeated message")
		}
		attempt := min(calls.Add(1)-1, 2)
		if status := fixture.status[attempt]; status != 0 {
			w.WriteHeader(status)
		}
		payload := fixture.replies[attempt]
		if _, err := io.WriteString(w, payload); err != nil {
			t.Error(err)
		}
	})
	if fixture.wrap != nil {
		handler = fixture.wrap(handler)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	origin, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := server.Client()
	transport := client.Transport
	client.Transport = cmdbFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != fixture.host {
			return nil, errors.New("unexpected chat authority")
		}
		local := r.Clone(r.Context())
		local.URL.Host = origin.Host
		return transport.RoundTrip(local)
	})
	publisher, err := delivery.NewPublisher(ctx, store, []delivery.Destination{dest}, client)
	if err != nil {
		t.Fatal(err)
	}
	publishing, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(publishing, delivery.PublisherLive) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status) VALUES ('tenant','project','operation_delayed','wecom-target','instance','','','applying'),('tenant','project','firewall_scan_detected','excluded','site-firewall','','','detected')")
	wait, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var held bool
	for !held && wait.Err() == nil {
		if err := db.QueryRowContext(wait, "SELECT EXISTS(SELECT FROM cmp_operation_event_outbox WHERE sink_id=$1 AND attempts=1 AND http_status=429 AND available_at>statement_timestamp()+interval '45 seconds')", sink).Scan(&held); err != nil {
			t.Fatal(err)
		}
		if !held {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if !held {
		t.Fatal("chat limit did not delay the next attempt")
	}
	exec("UPDATE cmp_operation_event_outbox SET available_at=statement_timestamp() WHERE sink_id=$1", sink)
	waitDeliveryRows(t, db, "failed_at", "project.alert.opened", 1, sink)
	var page alerts.AlertDeliveryPage
	request("GET", projectDeliveryPath, "admin", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].Channel != fixture.channel || page.Items[0].Reason != "receiver_rejected" || !page.Items[0].RetryAvailable {
		t.Fatalf("unexpected chat failure: %+v", page)
	}
	item := page.Items[0]
	retry := projectDeliveryPath + "/" + item.Sink + "/" + item.ID + "/retry"
	payload := workspaceJSON(t, map[string]time.Time{"failed_at": item.FailedAt})
	request("POST", retry, "viewer", payload, 403, nil)
	request("POST", retry, "admin", payload, 200, nil)
	waitDeliveryRows(t, db, "delivered_at", "project.alert.opened", 1, sink)
	request("GET", projectDeliveryPath+"?view=history", "admin", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].Channel != fixture.channel || page.Items[0].DeliveryStatus != "delivered" {
		t.Fatalf("unexpected retry history: %+v", page)
	}
	exec("UPDATE cmp_project_alerts SET resolved_at=clock_timestamp(),revision=revision+1 WHERE subject_id='wecom-target'")
	waitDeliveryRows(t, db, "delivered_at", "project.alert.resolved", 1, sink)
	original := <-messages
	if second, third := <-messages, <-messages; second != original || third != original || !strings.Contains(original, item.ID) {
		t.Fatal("chat retries did not preserve delivery identity")
	}
	if resolved := <-messages; !strings.Contains(resolved, "project.alert.resolved") || calls.Load() != 4 {
		t.Fatal("missing recovery or unexpected ungrouped delivery")
	}
}
