package cloudtest

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
)

const (
	fixtureAlibabaAuditForeign uint32 = 100 + iota
	fixtureAlibabaAuditCyclicCursor
	fixtureAlibabaAuditEndlessPages
	fixtureAlibabaAuditFailedWrite
	fixtureAlibabaAuditAsyncWrite
)

const fixtureAlibabaAuditCursor = "fixture-ecs-audit-page-"

func (f *instanceResizeFixture) serveAlibabaResizeAudit(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	if r.Header.Get("X-ACS-Action") != "LookupEvents" || r.Header.Get("X-ACS-Version") != "2020-07-06" ||
		r.Header.Get("X-ACS-Security-Token") != fixtureLaunchSession || !validFixtureAlibabaSignature(r, fixtureLaunchKey, fixtureLaunchSecret) {
		return false
	}
	query := r.URL.Query()
	start, startErr := time.Parse(time.RFC3339, query.Get("StartTime"))
	end, endErr := time.Parse(time.RFC3339, query.Get("EndTime"))
	eventAt := time.Unix(f.auditEventAt.Load(), 0).UTC()
	marker := f.auditMarker.Load()
	if startErr != nil || endErr != nil || marker == nil || end.Sub(start) > 12*time.Minute ||
		eventAt.Before(start) || eventAt.After(end) || query.Get("MaxResults") != "50" ||
		query.Get("LookupAttribute.1.Key") != "ServiceName" || query.Get("LookupAttribute.1.Value") != "Ecs" ||
		query.Get("LookupAttribute.2.Key") != "ResourceName" || query.Get("LookupAttribute.2.Value") != f.id {
		return false
	}
	page := 1
	if cursor := query.Get("NextToken"); cursor != "" {
		suffix, ok := strings.CutPrefix(cursor, fixtureAlibabaAuditCursor)
		var err error
		page, err = strconv.Atoi(suffix)
		if !ok || err != nil || page < 2 {
			return false
		}
	}
	f.auditReads.Add(1)
	mode := f.auditMode.Load()
	if mode == fixtureResizeAuditDenied {
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	if mode == fixtureResizeAuditMissing {
		testsupport.WriteJSON(t, w, map[string]any{"Events": []any{}})
		return true
	}
	request, token, next := instanceResizeReceipt, *marker, ""
	if page == 1 || mode == fixtureAlibabaAuditEndlessPages || mode == fixtureAlibabaAuditCyclicCursor {
		request, token = "fixture-other-alibaba-request", "fixture-other-alibaba-token"
		next = fixtureAlibabaAuditCursor + strconv.Itoa(page+1)
	}
	switch mode {
	case fixtureAlibabaAuditCyclicCursor:
		next = fixtureAlibabaAuditCursor + "2"
	case fixtureAlibabaAuditForeign:
		request, token = "fixture-other-alibaba-request", "fixture-other-alibaba-token"
	case fixtureResizeAuditMultiple:
		token = *marker
	}
	testsupport.WriteJSON(t, w, map[string]any{
		"Events": []any{f.alibabaResizeAuditEvent(mode, request, token, eventAt)}, "NextToken": next,
	})
	return true
}

func (f *instanceResizeFixture) alibabaResizeAuditEvent(mode uint32, request, token string, at time.Time) map[string]any {
	account, target, region := f.account, f.target, f.region
	switch mode {
	case fixtureResizeAuditWrongAccount:
		account = "1000000000000099"
	case fixtureResizeAuditWrongTarget:
		target = f.original
	case fixtureResizeAuditWrongRegion:
		region = "cn-shanghai"
	case fixtureResizeAuditOldEvent:
		at = at.Add(-time.Hour)
	}
	event := map[string]any{
		"requestId": request, "eventName": "ModifyInstanceSpec", "acsRegion": region, "eventTime": at.Format(time.RFC3339),
		"eventType": "ApiCall", "eventRW": "Write", "serviceName": "Ecs", "apiVersion": "2014-05-26",
		"requestParameters": map[string]any{
			"ClientToken": token, "InstanceId": f.id, "InstanceType": target,
			"Async": mode == fixtureAlibabaAuditAsyncWrite, "AllowMigrateAcrossZone": "false",
		},
		"responseElements": map[string]string{"RequestId": request},
		"userIdentity":     map[string]string{"accountId": account, "sessionContext": fixtureResizeAuditPrivateValue},
	}
	if mode == fixtureAlibabaAuditFailedWrite {
		event["errorCode"] = "LastTokenProcessing"
	}
	return event
}
