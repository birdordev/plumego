package apitest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

const projectDeliveryPath = "/v1/tenants/tenant/projects/project/alert-delivery-failures"

func TestAcceptanceAlertDeliveryRetry(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	exec := func(query string, values ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, values...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_projects VALUES ('tenant','other');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','other','admin','admin');`)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, actor, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if actor != "" {
			r.Header.Set("Authorization", "Bearer "+tokens[actor])
		}
		if method == http.MethodPost || body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		return w
	}
	send := func(method, path, actor, body string, status int, result any) string {
		t.Helper()
		w := request(method, path, actor, body)
		if w.Code != status {
			t.Fatalf("%s %s as %s: expected %d got %d: %s", method, path, actor, status, w.Code, w.Body)
		}
		if result != nil {
			testsupport.DecodeProjectData(t, w, result)
		}
		return w.Body.String()
	}
	group := "/v1/tenants/tenant/projects/project/alert-notification-groups/responders"
	send("PUT", group, "admin", `{"after":0,"enabled":true,"rules":["operation_delayed"]}`, 200, nil)
	hook, rejectHook, webDeliveries, secret := failedAlertWebhook(t)
	mail, rejectMail, mailDeliveries := failedAlertSMTP(t)
	store := delivery.NewStore(db)
	cfgs := []delivery.Config{
		{ID: "retry-hook", Tenant: "tenant", Project: "project", Endpoint: hook.URL + "/private-receiver", Secret: secret, IncludeAlerts: true, AlertGroup: "responders"},
		{ID: "retry-mail", Tenant: "tenant", Project: "project", SMTP: &mail, IncludeAlerts: true, AlertGroup: "responders"},
	}
	var destinations []delivery.Destination
	for _, cfg := range cfgs {
		target, err := delivery.NewDestination(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Register(t.Context(), target); err != nil {
			t.Fatal(err)
		}
		destinations = append(destinations, target)
	}
	publisher, err := delivery.NewPublisher(t.Context(), store, destinations, hook.Client())
	if err != nil {
		t.Fatal(err)
	}
	publishing, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(publishing, delivery.PublisherLive) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	exec(`INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
		VALUES ('tenant','project','operation_delayed','failed-delivery-fixture','instance','','','applying')`)
	waitDeliveryRows(t, db, "failed_at", "project.alert.opened", 2, "retry-hook", "retry-mail")
	hookBefore := <-webDeliveries
	smtpBefore := <-mailDeliveries
	// 模拟两个接收端在同一微秒记录同一个事件的终态失败。
	exec(`UPDATE cmp_operation_event_outbox SET failed_at=statement_timestamp()
		WHERE sink_id IN ('retry-hook','retry-mail') AND alert_id IS NOT NULL`)
	send("GET", projectDeliveryPath, "", "", 401, nil)
	send("GET", projectDeliveryPath, "viewer", "", 403, nil)
	send("GET", projectDeliveryPath+"?limit=1&limit=2", "admin", "", 400, nil)
	var first, second, other alerts.AlertDeliveryPage
	send("GET", projectDeliveryPath+"?limit=1", "admin", "", 200, &first)
	if len(first.Items) != 1 || first.Next == "" {
		t.Fatalf("first page was not bounded: %+v", first)
	}
	send("GET", projectDeliveryPath+"?limit=1&cursor="+url.QueryEscape(first.Next), "admin", "", 200, &second)
	if len(second.Items) != 1 || second.Next != "" || second.Items[0].ID != first.Items[0].ID || second.Items[0].Sink == first.Items[0].Sink {
		t.Fatalf("same-time same-ID events were lost by pagination: %+v %+v", first, second)
	}
	send("GET", projectDeliveryPath+"?view=history&cursor="+url.QueryEscape(first.Next), "admin", "", 400, nil)
	otherPath := strings.Replace(projectDeliveryPath, "/project/", "/other/", 1)
	send("GET", otherPath+"?cursor="+url.QueryEscape(first.Next), "admin", "", 200, &other)
	if len(other.Items) != 0 {
		t.Fatalf("other project obtained the failure: %+v", other)
	}
	items := make(map[string]alerts.AlertDeliveryFailure)
	for _, row := range append(first.Items, second.Items...) {
		items[row.Channel] = row
	}
	web, smtp := items["webhook"], items["smtp"]
	if !web.RetryAvailable || web.HTTPStatus == nil || *web.HTTPStatus != 400 || web.Reason != "receiver_rejected" ||
		!smtp.RetryAvailable || smtp.HTTPStatus != nil || smtp.Reason != "smtp_rejected" || len(items) != 2 {
		t.Fatalf("channel evidence mismatch: %+v", items)
	}
	reference := web.AlertID[len(web.AlertID)-6:]
	filter := "ref=" + reference
	var filtered, filteredNext, receiver alerts.AlertDeliveryPage
	send("GET", projectDeliveryPath+"?limit=1&"+filter, "admin", "", 200, &filtered)
	if len(filtered.Items) != 1 || filtered.Next == "" || filtered.Items[0].AlertID != web.AlertID {
		t.Fatalf("filtered failures missing pagination: %+v", filtered)
	}
	pageQuery := "?limit=1&cursor=" + url.QueryEscape(filtered.Next)
	send("GET", projectDeliveryPath+pageQuery+"&"+filter, "admin", "", 200, &filteredNext)
	if len(filteredNext.Items) != 1 || filteredNext.Next != "" || filteredNext.Items[0].Sink == filtered.Items[0].Sink {
		t.Fatalf("filtered page lost the other destination: %+v", filteredNext)
	}
	send("GET", projectDeliveryPath+pageQuery, "admin", "", 400, nil)
	send("GET", projectDeliveryPath+pageQuery+"&"+filter+"&sink=retry-hook", "admin", "", 400, nil)
	send("GET", projectDeliveryPath+"?"+filter+"&sink=retry-hook", "admin", "", 200, &receiver)
	if len(receiver.Items) != 1 || receiver.Items[0].Sink != web.Sink || receiver.Items[0].ID != web.ID {
		t.Fatalf("combined filter returned another destination or alert: %+v", receiver)
	}
	wrongReference := "000000"
	if reference == wrongReference {
		wrongReference = "ffffff"
	}
	var absent alerts.AlertDeliveryPage
	send("GET", projectDeliveryPath+"?ref="+wrongReference, "admin", "", 200, &absent)
	if len(absent.Items) != 0 || absent.Next != "" {
		t.Fatalf("a different alert reference matched: %+v", absent)
	}
	send("GET", otherPath+"?"+filter+"&sink=retry-hook", "admin", "", 200, &other)
	if len(other.Items) != 0 {
		t.Fatalf("filtered failure escaped the project: %+v", other)
	}
	send("GET", projectDeliveryPath+"?ref=INVALID", "admin", "", 400, nil)
	send("GET", projectDeliveryPath+"?sink=not%2Fa%2Fsink", "admin", "", 400, nil)
	retrySuffix := func(item alerts.AlertDeliveryFailure) string { return "/" + item.Sink + "/" + item.ID + "/retry" }
	retryBody := func(item alerts.AlertDeliveryFailure) string {
		return workspaceJSON(t, map[string]time.Time{"failed_at": item.FailedAt})
	}
	send("POST", projectDeliveryPath+retrySuffix(web), "reviewer", retryBody(web), 403, nil)
	send("POST", otherPath+retrySuffix(web), "admin", retryBody(web), 409, nil)
	incorrect := web
	incorrect.FailedAt = web.FailedAt.Add(time.Microsecond)
	send("POST", projectDeliveryPath+retrySuffix(web), "admin", retryBody(incorrect), 409, nil)
	incorrect.FailedAt = web.FailedAt.Add(time.Nanosecond)
	send("POST", projectDeliveryPath+retrySuffix(web), "admin", retryBody(incorrect), 400, nil)
	send("PUT", group, "admin", `{"after":1,"enabled":false,"rules":["operation_delayed"]}`, 200, nil)
	send("POST", projectDeliveryPath+retrySuffix(web), "admin", retryBody(web), 409, nil)
	send("PUT", group, "admin", `{"after":2,"enabled":true,"rules":["operation_delayed"]}`, 200, nil)
	exec(`ALTER TABLE cmp_project_audit ADD CONSTRAINT fixture_reject_retry CHECK (action<>'delivery_requeued') NOT VALID`)
	send("POST", projectDeliveryPath+retrySuffix(web), "admin", retryBody(web), 503, nil)
	waitDeliveryRows(t, db, "failed_at", "project.alert.opened", 2, "retry-hook", "retry-mail")
	exec("ALTER TABLE cmp_project_audit DROP CONSTRAINT fixture_reject_retry")

	rejectHook.Store(false)
	rejectMail.Store(false)
	path, body := projectDeliveryPath+retrySuffix(web), retryBody(web)
	retries := make(chan *httptest.ResponseRecorder, 2)
	for range cap(retries) {
		go func() { retries <- request("POST", path, "admin", body) }()
	}
	var receipt [2]alerts.AlertDeliveryRetry
	for i := range receipt {
		w := <-retries
		if w.Code != 200 {
			t.Fatalf("concurrent retry returned %d: %s", w.Code, w.Body)
		}
		testsupport.DecodeProjectData(t, w, &receipt[i])
	}
	if receipt[0] != receipt[1] || receipt[0].ID != web.ID {
		t.Fatalf("concurrent calls did not reuse the result: %+v", receipt)
	}
	send("POST", projectDeliveryPath+retrySuffix(smtp), "admin", retryBody(smtp), 200, nil)
	waitDeliveryRows(t, db, "delivered_at", "project.alert.opened", 2, "retry-hook", "retry-mail")
	if again := <-webDeliveries; again != hookBefore || again.ID != web.ID {
		t.Fatalf("Webhook event ID or payload changed on retry: %+v", again)
	}
	if again := <-mailDeliveries; again != smtpBefore || !strings.Contains(again, "Message-ID: <"+smtp.ID+"@cloud-manager.invalid>") {
		t.Fatal("SMTP message or Message-ID changed on retry")
	}
	var count int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit
		WHERE category='alert' AND action='delivery_requeued'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("retry audit missing or duplicated: %d %v", count, err)
	}
	var history alerts.AlertDeliveryPage
	serialized := send("GET", projectDeliveryPath+"?view=history", "admin", "", 200, &history)
	if len(history.Items) != 2 || strings.Contains(serialized, "private-recipient") || strings.Contains(serialized, "private-receiver") || strings.Contains(serialized, secret) {
		t.Fatalf("retry history is incomplete or exposed a destination: %d", len(history.Items))
	}
	for _, row := range history.Items {
		if row.DeliveryStatus != "delivered" || row.RequeuedAt == nil || row.RetryAvailable {
			t.Fatalf("history did not show current delivery evidence: %+v", row)
		}
	}
	var receiverHistory alerts.AlertDeliveryPage
	send("GET", projectDeliveryPath+"?view=history&"+filter+"&sink=retry-mail", "admin", "", 200, &receiverHistory)
	if len(receiverHistory.Items) != 1 || receiverHistory.Items[0].Sink != smtp.Sink || receiverHistory.Items[0].AlertID != smtp.AlertID ||
		receiverHistory.Items[0].DeliveryStatus != "delivered" {
		t.Fatalf("history filter lost the matching retry: %+v", receiverHistory)
	}
	send("GET", projectDeliveryPath+"?view=history&ref="+wrongReference, "admin", "", 200, &absent)
	if len(absent.Items) != 0 || absent.Next != "" {
		t.Fatalf("history filter matched a different alert reference: %+v", absent)
	}
	var historyFirst, historyNext alerts.AlertDeliveryPage
	send("GET", projectDeliveryPath+"?view=history&limit=1", "admin", "", 200, &historyFirst)
	if len(historyFirst.Items) != 1 || historyFirst.Next == "" {
		t.Fatalf("history first page missing a continuation: %+v", historyFirst)
	}
	send("GET", projectDeliveryPath+"?view=history&limit=1&cursor="+url.QueryEscape(historyFirst.Next), "admin", "", 200, &historyNext)
	if len(historyNext.Items) != 1 || historyNext.Next != "" || historyFirst.Items[0].Sink == historyNext.Items[0].Sink {
		t.Fatalf("invalid history continuation: %+v %+v", historyFirst, historyNext)
	}
	// 历史时间戳重复提交时只能读回原回执，不能改变后来形成的失败记录。
	exec(`UPDATE cmp_operation_event_outbox SET delivered_at=NULL,failed_at=statement_timestamp(),failure=$1
		WHERE sink_id='retry-hook' AND event_type='project.alert.opened'`, "unrecognized private failure detail")
	send("POST", path, "admin", body, 200, nil)
	waitDeliveryRows(t, db, "failed_at", "project.alert.opened", 1, "retry-hook", "retry-mail")
	var newer alerts.AlertDeliveryPage
	raw := send("GET", projectDeliveryPath, "admin", "", 200, &newer)
	if len(newer.Items) != 1 || newer.Items[0].Reason != "unknown" || strings.Contains(raw, "unrecognized private failure detail") {
		t.Fatal("old retry changed the later failure or exposed a raw reason")
	}
	rejectHook.Store(true)
	rejectMail.Store(true)
	exec(`UPDATE cmp_project_alerts SET resolved_at=statement_timestamp(),revision=revision+1 WHERE subject_id='failed-delivery-fixture'`)
	waitDeliveryRows(t, db, "failed_at", "project.alert.resolved", 2, "retry-hook", "retry-mail")
	send("POST", projectDeliveryPath+retrySuffix(newer.Items[0]), "admin", retryBody(newer.Items[0]), 409, nil)
	var recovered alerts.AlertDeliveryPage
	send("GET", projectDeliveryPath, "admin", "", 200, &recovered)
	var eligible bool
	for _, row := range recovered.Items {
		if row.Topic != "project.alert.resolved" {
			continue
		}
		if row.Channel == "webhook" {
			send("POST", projectDeliveryPath+retrySuffix(row), "admin", retryBody(row), 409, nil)
			continue
		}
		eligible = row.RetryAvailable
		rejectMail.Store(false)
		send("POST", projectDeliveryPath+retrySuffix(row), "admin", retryBody(row), 200, nil)
	}
	if !eligible {
		t.Fatal("recovery could not be retried after its opening event was delivered")
	}
	waitDeliveryRows(t, db, "delivered_at", "project.alert.resolved", 1, "retry-hook", "retry-mail")
}

type capturedAlertDelivery struct {
	Rule, AlertID, ResolutionReason string
	SourceStatus                    string
	EventType                       string
	ID                              string
	SHA                             [32]byte
}

func failedAlertWebhook(t *testing.T) (*httptest.Server, *atomic.Bool, <-chan capturedAlertDelivery, string) {
	t.Helper()
	secret := strings.Repeat("delivery-fixture-", 4)
	reject := &atomic.Bool{}
	reject.Store(true)
	events := make(chan capturedAlertDelivery, 8)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(secret), Header: "X-Webhook-Signature", Prefix: "v1=",
			SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		var value struct {
			ID, Type, Rule   string
			AlertID          string `json:"alert_id"`
			ResolutionReason string `json:"resolution_reason"`
			SourceStatus     string `json:"source_status"`
		}
		if err != nil || json.Unmarshal(signed.Body, &value) != nil || value.Type != r.Header.Get("X-Webhook-Event") ||
			value.ID != r.Header.Get("X-Webhook-Delivery") {
			t.Error("the original signed alert identity did not match")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		select {
		case events <- capturedAlertDelivery{ID: value.ID, Rule: value.Rule, AlertID: value.AlertID, ResolutionReason: value.ResolutionReason, EventType: value.Type, SourceStatus: value.SourceStatus, SHA: sha256.Sum256(signed.Body)}:
		default:
			t.Error("unexpected webhook delivery")
		}
		if reject.Load() {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	return server, reject, events, secret
}

func waitDeliveryRows(t *testing.T, db *sql.DB, field, topic string, want int, sinks ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	tick := time.NewTicker(30 * time.Millisecond)
	defer tick.Stop()
	query := fmt.Sprintf(`SELECT count(*) FROM cmp_operation_event_outbox
		WHERE sink_id=ANY($2::text[]) AND event_type=$1 AND %s IS NOT NULL`, field)
	for {
		var total int
		if err := db.QueryRowContext(ctx, query, topic, sinks).Scan(&total); err != nil {
			t.Fatal(err)
		}
		if total == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("expected %d %s rows for %s, observed %d", want, field, topic, total)
		case <-tick.C:
		}
	}
}
