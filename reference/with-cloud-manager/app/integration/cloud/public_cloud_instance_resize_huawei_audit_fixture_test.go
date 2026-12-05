package cloudtest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
)

const (
	fixtureHuaweiTraceForeign uint32 = 200 + iota
	fixtureHuaweiTraceCycle
	fixtureHuaweiTraceOrder
	fixtureHuaweiTraceWrongResource
)

const fixtureHuaweiResizeTraceCursor = "910410eb-3124-41a5-a56d-02655b9a20a0"

func (f *instanceResizeFixture) serveHuaweiResizeTrace(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	if r.Method != http.MethodGet || r.URL.Path != "/v3/"+fixtureHuaweiProject+"/traces" || r.Header.Get("X-Auth-Token") != fixtureHuaweiIAM {
		return false
	}
	q := r.URL.Query()
	from, fromErr := strconv.ParseInt(q.Get("from"), 10, 64)
	to, toErr := strconv.ParseInt(q.Get("to"), 10, 64)
	eventTime := f.auditEventAt.Load()
	if fromErr != nil || toErr != nil || eventTime < from || eventTime > to || to-from > (12*time.Minute).Milliseconds() ||
		q.Get("trace_type") != "system" || q.Get("service_type") != "ECS" || q.Get("resource_type") != "ecs" ||
		q.Get("resource_id") != f.id || q.Get("trace_name") != "resizeServer" || q.Get("limit") != "50" {
		return false
	}
	next := q.Get("next")
	if next != "" && next != fixtureHuaweiResizeTraceCursor {
		return false
	}
	f.auditReads.Add(1)
	mode := f.auditMode.Load()
	if mode == fixtureResizeAuditDenied {
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	if mode == fixtureResizeAuditMissing {
		testsupport.WriteJSON(t, w, map[string]any{"traces": []any{}, "meta_data": map[string]int{"count": 0}})
		return true
	}
	request, id, marker := fixtureHuaweiResizeRequestID, "82533633-5b81-411a-a16b-61cbc4ee9b0b", ""
	if next == "" || mode == fixtureHuaweiTraceCycle {
		request, id, marker = "fixture-other-huawei-request", fixtureHuaweiResizeTraceCursor, fixtureHuaweiResizeTraceCursor
	}
	switch mode {
	case fixtureHuaweiTraceForeign:
		request = "fixture-other-huawei-request"
	case fixtureResizeAuditMultiple:
		request = fixtureHuaweiResizeRequestID
	}
	data := map[string]any{"count": 1}
	if marker != "" {
		data["marker"] = marker
	}
	event, err := f.huaweiResizeTraceEvent(mode, id, request, eventTime)
	if err != nil {
		t.Error(err)
		return false
	}
	testsupport.WriteJSON(t, w, map[string]any{"traces": []any{event}, "meta_data": data})
	return true
}

func (f *instanceResizeFixture) huaweiResizeTraceEvent(mode uint32, id, request string, eventAt int64) (map[string]any, error) {
	account, target, resource := f.account, f.target, f.id
	order := ""
	switch mode {
	case fixtureResizeAuditWrongAccount:
		account = "0234567890abcdef1234567890abcdef"
	case fixtureResizeAuditWrongTarget:
		target = f.original
	case fixtureResizeAuditOldEvent:
		eventAt -= time.Hour.Milliseconds()
	case fixtureHuaweiTraceOrder:
		order = "fixture-order"
	case fixtureHuaweiTraceWrongResource:
		resource = "30000000-0000-4000-8000-000000000099"
	}
	body, err := json.Marshal(map[string]any{"resize": map[string]string{"flavorRef": target}})
	if err != nil {
		return nil, err
	}
	reply, err := json.Marshal(map[string]string{"job_id": instanceResizeReceipt, "order_id": order})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"trace_id": id, "request_id": request, "resource_id": resource, "trace_name": "resizeServer",
		"trace_type": "ApiCall", "trace_rating": "normal", "service_type": "ECS", "resource_type": "ecs",
		"time": eventAt, "code": "202", "read_only": false, "request": string(body), "response": string(reply),
		"user": map[string]any{"account_id": account, "session_context": map[string]string{"fixture": fixtureResizeAuditPrivateValue}},
	}, nil
}
