package cloudtest

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

const (
	fixtureSequence        = int64(9007199254740992)
	eventStreamAdmin       = "fixture-operation-stream-project-admin"
	eventStreamFixturePath = "/v1/tenants/lab/projects/compute/operations/stream-fixture/events/stream"
	eventStreamMemberPath  = "/v1/tenants/lab/projects/compute/members/viewer"
)

func prepareProjectOperationEventStream(t *testing.T) (*sql.DB, http.Handler) {
	t.Helper()
	db, app := prepareFreshnessReport(t)
	digest := sha256.Sum256([]byte(eventStreamAdmin))
	execFreshness(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('lab','stream-admin','service','fixture','stream-admin');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
		VALUES ('lab','compute','stream-admin','admin');`)
	execFreshness(t, db, `INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','stream-admin',now()+interval '10 minutes')`, digest[:])
	execFreshness(t, db, `INSERT INTO cmp_instance_operations
		(operation_id,tenant_id,project_id,principal_id,account_id,region,resource_kind,action,status,
		 idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision)
		VALUES ('stream-fixture','lab','compute','viewer','ali','cn-test','network','create-network','applying',
		 'stream-fixture',decode(repeat('00',32),'hex'),1,1,0)`)
	return db, app
}

func TestAcceptanceProjectOperationEventStream(t *testing.T) {
	db, app := prepareProjectOperationEventStream(t)
	const admin = eventStreamAdmin
	insert := func(offset int64, status string) {
		t.Helper()
		execFreshness(t, db, `INSERT INTO cmp_instance_operation_events (event_id,operation_id,status)
			OVERRIDING SYSTEM VALUE VALUES ($1,'stream-fixture',$2)`, fixtureSequence+offset, status)
	}
	insert(1, "queued")
	insert(2, "applying")
	server := httptest.NewServer(app)
	t.Cleanup(server.Close)
	server.Client().Timeout = 12 * time.Second
	const path = eventStreamFixturePath
	call := func(method, path, token string, headers []string, status int, extras ...http.Header) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		for _, value := range headers {
			req.Header.Add("Last-Event-ID", value)
		}
		for _, extra := range extras {
			for key, values := range extra {
				for _, value := range values {
					req.Header.Add(key, value)
				}
			}
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = res.Body.Close() })
		if res.StatusCode != status {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("stream returned %d, want %d: %s", res.StatusCode, status, body)
		}
		return res
	}
	checkEvent := func(read *bufio.Reader, offset int64, status string) operations.OperationEvent {
		t.Helper()
		id, event, data := readOperationStreamFrame(t, read)
		var value operations.OperationEvent
		if err := json.Unmarshal([]byte(data), &value); err != nil || event != "operation" ||
			id != strconv.FormatInt(fixtureSequence+offset, 10) || value.Sequence != fixtureSequence+offset || value.Status != status ||
			!operations.ValidEventCursorFingerprint(value.CursorFingerprint) {
			t.Fatalf("unexpected stream event: id=%s event=%s data=%s err=%v", id, event, data, err)
		}
		return value
	}
	call("GET", path, "", nil, 401)
	call("GET", strings.Replace(path, "/compute/", "/shared/", 1), freshnessToken, nil, 403)
	call("GET", path+"?after=1&after=2", freshnessToken, nil, 400)
	call("GET", path+"?after=1;unknown=2", freshnessToken, nil, 400)
	call("GET", path, freshnessToken, []string{"1", "2"}, 400)
	head := call("HEAD", path, freshnessToken, nil, 200)
	if head.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal("HEAD did not describe the stream")
	}
	const firstPage = "?after=9007199254740993"
	first := call("GET", path+firstPage, freshnessToken, nil, 200)
	if first.Header.Get("Cache-Control") != "no-store" || first.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("wrong stream buffering policy: %v", first.Header)
	}
	checkEvent(bufio.NewReader(first.Body), 2, "applying")
	if err := first.Body.Close(); err != nil {
		t.Fatal(err)
	}

	insert(3, "observing")
	reconnected := call("GET", path+firstPage, freshnessToken, []string{"9007199254740994"}, 200)
	reader := bufio.NewReader(reconnected.Body)
	checkEvent(reader, 3, "observing")
	insert(4, "needs_review")
	fourth := checkEvent(reader, 4, "needs_review")
	const memberPath = eventStreamMemberPath
	scheduleResponse(t, app, "PUT", memberPath, admin, `"1"`, `{"role":"viewer","active":false}`, 200)
	insert(5, "succeeded")
	if _, event, _ := readOperationStreamFrame(t, reader); event != "access-revoked" {
		t.Fatalf("stream delivered data after permission revocation: %s", event)
	}
	call("GET", path, freshnessToken, nil, 403)

	scheduleResponse(t, app, "PUT", memberPath, admin, `"2"`, `{"role":"viewer","active":true}`, 200)
	afterLast := path + fmt.Sprintf("?after=%d", fixtureSequence+5)
	const tenantLimit = 8
	connections := make([]*http.Response, 0, 32)
	for range tenantLimit {
		connections = append(connections, call("GET", afterLast, freshnessToken, nil, 200))
	}
	limited := call("GET", afterLast, freshnessToken, nil, http.StatusTooManyRequests)
	if limited.Header.Get("Retry-After") != "2" || limited.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("tenant rejection is missing retry or cache policy: %v", limited.Header)
	}
	execFreshness(t, db, `INSERT INTO cmp_instance_operations
		(operation_id,tenant_id,project_id,principal_id,account_id,region,resource_kind,action,status,
		 idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision)
		VALUES ('stream-shared','lab','shared','viewer','tc','ap-test','network','create-network','applying',
		 'stream-shared',decode(repeat('00',32),'hex'),1,1,0)`)
	call("GET", "/v1/tenants/lab/projects/shared/operations/stream-shared/events/stream", freshnessToken, nil, http.StatusTooManyRequests)
	call("HEAD", afterLast, freshnessToken, nil, http.StatusOK)
	call("GET", afterLast, "", nil, http.StatusUnauthorized)
	for _, tenant := range []string{"foreign", "cold-one", "cold-two"} {
		token, tenantPath := prepareOperationStreamTenant(t, db, tenant)
		for range tenantLimit {
			connections = append(connections, call("GET", tenantPath, token, nil, 200))
		}
	}
	call("GET", afterLast, freshnessToken, nil, 503)
	for _, res := range connections {
		if err := res.Body.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// Wait for cancellation to propagate and confirm the connection quota can be reused.
	wait := time.Now().Add(2 * time.Second)
	for {
		req, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+afterLast, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+freshnessToken)
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode == 200 {
			break
		}
		if res.StatusCode != 503 && res.StatusCode != 429 || time.Now().After(wait) {
			t.Fatalf("stream capacity did not recover: %d", res.StatusCode)
		}
		time.Sleep(20 * time.Millisecond)
	}
	const terminalPreference = "operation-terminal-status"
	prefer := http.Header{"Prefer": {terminalPreference}}
	anchor := func(fingerprint string) http.Header {
		return http.Header{"Operation-Event-Cursor-Fingerprint": {fingerprint}}
	}
	call("HEAD", afterLast, freshnessToken, nil, http.StatusOK, prefer)
	execFreshness(t, db, `WITH scope AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until,running)
		VALUES ('lab','ali','cn-test','network',1,now(),false) RETURNING scope_id
	), asset AS (
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'vpc-stream','stream fixture','available',1 FROM scope RETURNING scope_id,external_id
	)
	UPDATE cmp_instance_operations AS o SET status='succeeded',scope_id=asset.scope_id,external_id=asset.external_id
	FROM asset WHERE o.operation_id='stream-fixture'`)
	fourthPath := path + fmt.Sprintf("?after=%d", fixtureSequence+4)
	unfinished := call("GET", fourthPath, freshnessToken, nil, http.StatusOK, prefer, anchor(fourth.CursorFingerprint))
	if unfinished.Header.Get("Operation-Event-Cursor-Verified") != "true" {
		t.Fatal("stream did not confirm a matching event fingerprint")
	}
	fifth := checkEvent(bufio.NewReader(unfinished.Body), 5, "succeeded")
	if err := unfinished.Body.Close(); err != nil {
		t.Fatal(err)
	}
	// The same event from the JSON history must anchor a fresh connection.
	historyPath := strings.TrimSuffix(path, "/stream")
	pagedFromFourth := historyPath + fourthPath[len(path):] + "&after_fingerprint=" + fourth.CursorFingerprint
	history := call("GET", pagedFromFourth, freshnessToken, nil, http.StatusOK)
	var envelope struct {
		Data operations.EventPage `json:"data"`
	}
	if err := json.NewDecoder(history.Body).Decode(&envelope); err != nil || len(envelope.Data.Events) != 1 ||
		envelope.Data.Events[0].CursorFingerprint != fifth.CursorFingerprint || envelope.Data.VerifiedAfterFingerprint != fourth.CursorFingerprint {
		t.Fatalf("paginated event did not match its streamed counterpart: %+v, %v", envelope, err)
	}
	lastID := []string{strconv.FormatInt(fixtureSequence+5, 10)}
	pagedFromFifth := historyPath + "?after=" + lastID[0] + "&after_fingerprint=" + fifth.CursorFingerprint
	call("GET", historyPath+"?after_fingerprint="+fifth.CursorFingerprint, freshnessToken, nil, http.StatusBadRequest)
	call("GET", pagedFromFifth+"&after_fingerprint="+fifth.CursorFingerprint, freshnessToken, nil, http.StatusBadRequest)
	ended := call("GET", path+firstPage, freshnessToken, lastID, http.StatusNoContent, prefer, anchor(fifth.CursorFingerprint))
	if ended.Header.Get("Operation-Status") != "succeeded" || ended.Header.Get("Preference-Applied") != terminalPreference ||
		ended.Header.Get("Cache-Control") != "no-store" || ended.Header.Get("Operation-Event-Cursor-Verified") != "true" {
		t.Fatalf("wrong terminal response: %v", ended.Header)
	}
	call("GET", afterLast, "", nil, http.StatusUnauthorized, prefer)
	call("HEAD", afterLast, freshnessToken, nil, http.StatusBadRequest, anchor(fifth.CursorFingerprint))
	call("HEAD", path, freshnessToken, nil, http.StatusBadRequest, prefer, anchor(fifth.CursorFingerprint))
	call("HEAD", afterLast, freshnessToken, nil, http.StatusBadRequest, prefer, anchor("wrong"))
	call("HEAD", afterLast, freshnessToken, nil, http.StatusBadRequest, prefer, anchor(fifth.CursorFingerprint), anchor(fifth.CursorFingerprint))
	call("HEAD", path+fmt.Sprintf("?after=%d", fixtureSequence+6), freshnessToken, nil, http.StatusOK)
	execFreshness(t, db, `DELETE FROM cmp_instance_operation_events WHERE operation_id='stream-fixture' AND event_id=$1`, fixtureSequence+5)
	restored := call("GET", path+firstPage, freshnessToken, lastID, http.StatusConflict, prefer, anchor(fifth.CursorFingerprint))
	if restored.Header.Get("Operation-Event-Last-Sequence") != strconv.FormatInt(fixtureSequence+4, 10) ||
		restored.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("cursor conflict was missing the restored event position: %v", restored.Header)
	}
	call("GET", pagedFromFifth, freshnessToken, nil, http.StatusConflict)
	insert(6, "succeeded")
	checkDiverged := func() {
		t.Helper()
		conflict := call("GET", path+firstPage, freshnessToken, lastID, http.StatusConflict, prefer, anchor(fifth.CursorFingerprint))
		if conflict.Header.Get("Operation-Event-Cursor-Conflict") != "diverged" ||
			conflict.Header.Get("Operation-Event-Last-Sequence") != strconv.FormatInt(fixtureSequence+6, 10) ||
			conflict.Header.Get("Operation-Event-Cursor-Verified") != "" {
			t.Fatalf("stream failed to report divergent history: %v", conflict.Header)
		}
	}
	checkDiverged()
	call("GET", pagedFromFifth, freshnessToken, nil, http.StatusConflict)
	execFreshness(t, db, `INSERT INTO cmp_instance_operation_events (event_id,operation_id,status,recorded_at)
		OVERRIDING SYSTEM VALUE VALUES ($1,'stream-fixture','succeeded',$2)`, fifth.Sequence, fifth.RecordedAt.Add(time.Microsecond))
	checkDiverged()
	call("GET", pagedFromFifth, freshnessToken, nil, http.StatusConflict)
	call("GET", strings.Replace(pagedFromFifth, "/compute/", "/shared/", 1), freshnessToken, nil, http.StatusForbidden)
	denied := call("GET", strings.Replace(path, "/compute/", "/shared/", 1)+"?after=9007199254740997",
		freshnessToken, nil, http.StatusForbidden, prefer, anchor(fifth.CursorFingerprint))
	if denied.Header.Get("Operation-Event-Last-Sequence") != "" || denied.Header.Get("Operation-Event-Cursor-Conflict") != "" {
		t.Fatal("unauthorized request received an operation cursor")
	}
	call("GET", afterLast, freshnessToken, nil, 200)
	drain, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := server.Config.Shutdown(drain); err != nil {
		t.Fatalf("open event stream prevented graceful shutdown: %v", err)
	}
}

func prepareOperationStreamTenant(t *testing.T, db *sql.DB, tenant string) (token, path string) {
	t.Helper()
	operation := "stream-" + tenant
	token = "fixture-operation-stream-viewer-" + tenant
	digest := sha256.Sum256([]byte(token))
	execFreshness(t, db, `INSERT INTO cmp_tenants VALUES ($1) ON CONFLICT DO NOTHING`, tenant)
	execFreshness(t, db, `INSERT INTO cmp_projects VALUES ($1,'compute') ON CONFLICT DO NOTHING`, tenant)
	execFreshness(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ($1,'viewer','service','fixture','stream-viewer')`, tenant)
	execFreshness(t, db, `INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
		VALUES ($1,'compute','viewer','viewer')`, tenant)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ($1,'stream-cloud','compute','tencent-cvm',$2,'fixture/private-stream','read_only')`, tenant, operation)
	execFreshness(t, db, `INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,$2,'viewer',now()+interval '10 minutes')`, digest[:], tenant)
	execFreshness(t, db, `INSERT INTO cmp_instance_operations
		(operation_id,tenant_id,project_id,principal_id,account_id,region,resource_kind,action,status,
		 idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision)
		VALUES ($1,$2,'compute','viewer','stream-cloud','ap-test','network','create-network','applying',
		 $1,decode(repeat('00',32),'hex'),1,1,0)`, operation, tenant)
	return token, "/v1/tenants/" + tenant + "/projects/compute/operations/" + operation + "/events/stream"
}

func readOperationStreamFrame(t *testing.T, reader *bufio.Reader) (id, event, data string) {
	t.Helper()
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		line = strings.TrimSuffix(line, "\n")
		if value, ok := strings.CutPrefix(line, "id: "); ok {
			id = value
		}
		if value, ok := strings.CutPrefix(line, "event: "); ok {
			event = value
		}
		if value, ok := strings.CutPrefix(line, "data: "); ok {
			data = value
		}
		if line == "" && event != "" {
			return id, event, data
		}
	}
}
