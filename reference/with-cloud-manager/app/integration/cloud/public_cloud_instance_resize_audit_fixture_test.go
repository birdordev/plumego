package cloudtest

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
)

const (
	fixtureResizeAuditMissing uint32 = iota + 1
	fixtureResizeAuditDenied
	fixtureResizeAuditMultiple
	fixtureResizeAuditWrongAccount
	fixtureResizeAuditWrongTarget
	fixtureResizeAuditWrongRegion
	fixtureResizeAuditOldEvent
)

const fixtureResizeAuditPrivateValue = "fixture-private-audit-session-value"

func (f *instanceResizeFixture) serveTencentResizeAudit(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil || r.Header.Get("X-TC-Action") != "DescribeEvents" || r.Header.Get("X-TC-Version") != "2019-03-19" ||
		r.Header.Get("X-TC-Region") != f.region || r.Header.Get("X-TC-Token") != fixtureLaunchSession ||
		r.Header.Get("X-TC-RequestClient") != "" || !validFixtureTencentSignature(r, body, fixtureLaunchKey, fixtureLaunchSecret) {
		return false
	}
	var input struct {
		StartTime, EndTime int64
		MaxResults         int
		LookupAttributes   []struct{ AttributeKey, AttributeValue string }
	}
	eventAt := f.auditEventAt.Load()
	if json.Unmarshal(body, &input) != nil || input.MaxResults != 2 ||
		len(input.LookupAttributes) != 3 || input.StartTime > eventAt || input.EndTime < eventAt || input.EndTime-input.StartTime > 12*60 {
		return false
	}
	filters := make(map[string]string, len(input.LookupAttributes))
	for _, filter := range input.LookupAttributes {
		filters[filter.AttributeKey] = filter.AttributeValue
	}
	receipt := instanceResizeReceipt
	if f.tencentForeignJob.Load() {
		receipt = foreignTencentResizeReceipt
	}
	marker := f.auditMarker.Load()
	if marker == nil || filters["RequestId"] != receipt || filters["EventName"] != "ResetInstancesType" || filters["ActionType"] != "Write" {
		return false
	}
	f.auditReads.Add(1)
	mode := f.auditMode.Load()
	var rows []map[string]string
	switch mode {
	case fixtureResizeAuditDenied:
		w.WriteHeader(http.StatusForbidden)
		return true
	case fixtureResizeAuditMissing:
	default:
		client := *marker
		if receipt == foreignTencentResizeReceipt {
			client = "different-cvm-client"
		}
		row := f.tencentResizeAuditEvent(t, mode, receipt, client, eventAt)
		rows = append(rows, row)
		if mode == fixtureResizeAuditMultiple {
			rows = append(rows, row)
		}
	}
	testsupport.WriteJSON(t, w, map[string]any{"Response": map[string]any{"ListOver": true, "Events": rows}})
	return true
}

func (f *instanceResizeFixture) tencentResizeAuditEvent(t *testing.T, mode uint32, receipt, marker string, eventAt int64) map[string]string {
	t.Helper()
	account, target, region := f.account, f.target, f.region
	switch mode {
	case fixtureResizeAuditWrongAccount:
		account = "100000000099"
	case fixtureResizeAuditWrongTarget:
		target = f.original
	case fixtureResizeAuditWrongRegion:
		region = "ap-beijing"
	case fixtureResizeAuditOldEvent:
		eventAt -= 3600
	}
	parameters, err := json.Marshal(map[string]any{
		"InstanceIds": []string{f.id}, "InstanceType": target, "ForceStop": false,
	})
	if err != nil {
		t.Error(err)
		return nil
	}
	event, err := json.Marshal(map[string]any{
		"requestID": receipt, "eventName": "ResetInstancesType", "eventRegion": region, "eventTime": eventAt,
		"resourceType": "cvm", "actionType": "Write", "httpMethod": "POST", "apiErrorCode": 0,
		"userAgent": marker, "requestParameters": string(parameters),
		"userIdentity": map[string]string{"accountId": account, "sessionContext": fixtureResizeAuditPrivateValue},
	})
	if err != nil {
		t.Error(err)
		return nil
	}
	return map[string]string{"RequestID": receipt, "CloudAuditEvent": string(event)}
}
