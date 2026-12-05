package publiccloud

import (
	"context"
	"encoding/json"
	"time"

	"with-cloud-manager/internal/provider"
)

type tencentResizeAuditEvent struct {
	RequestID         string          `json:"requestID"`
	Name              string          `json:"eventName"`
	Region            string          `json:"eventRegion"`
	Time              json.Number     `json:"eventTime"`
	Action            string          `json:"actionType"`
	Method            string          `json:"httpMethod"`
	ResourceType      string          `json:"resourceType"`
	UserAgent         string          `json:"userAgent"`
	APIErrorCode      json.Number     `json:"apiErrorCode"`
	RequestParameters json.RawMessage `json:"requestParameters"`
	UserIdentity      struct {
		AccountID json.Number `json:"accountId"`
	} `json:"userIdentity"`
}

func (c *Client) tencentResizeAuditMatches(ctx context.Context, region string, change provider.InstanceResize, evidence provider.InstanceResizeEvidence, receipt string) (bool, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	start, end, err := instanceResizeAuditWindow(evidence.DispatchedAt, time.Now(), 90, time.Second)
	if err != nil {
		return false, err
	}
	type attribute struct{ AttributeKey, AttributeValue string }
	input := struct {
		StartTime, EndTime int64
		MaxResults         int
		LookupAttributes   []attribute
	}{start.Unix(), end.Unix(), 2, []attribute{
		{"RequestId", receipt}, {"EventName", tencentResizeInstanceAction}, {"ActionType", "Write"},
	}}
	var result struct {
		ListOver *bool
		Events   []struct{ RequestID, CloudAuditEvent string }
	}
	if err := c.tencentJSON(ctx, "cloudaudit", region, "DescribeEvents", "2019-03-19", input, &result); err != nil {
		return false, err
	}
	if result.ListOver == nil || !*result.ListOver || len(result.Events) > 1 {
		return false, invalid
	}
	if len(result.Events) == 0 {
		return false, nil
	}
	row := result.Events[0]
	var event tencentResizeAuditEvent
	if row.RequestID != receipt || json.Unmarshal([]byte(row.CloudAuditEvent), &event) != nil {
		return false, invalid
	}
	eventTime, err := event.Time.Int64()
	if err != nil || eventTime < start.Unix() || eventTime > end.Unix() || event.RequestID != receipt ||
		event.Name != tencentResizeInstanceAction || event.Region != region || event.Action != "Write" ||
		event.Method != "POST" || event.ResourceType != "cvm" || event.APIErrorCode != "0" ||
		event.UserIdentity.AccountID.String() != c.identity || event.UserAgent != evidence.AuditMarker {
		return false, nil
	}
	return tencentResizeAuditRequestMatches(event.RequestParameters, change), nil
}

func instanceResizeAuditWindow(dispatchedAt, now time.Time, retentionDays int, precision time.Duration) (time.Time, time.Time, error) {
	now = now.UTC().Truncate(precision)
	start := dispatchedAt.UTC().Add(-2 * time.Minute).Truncate(precision)
	end := dispatchedAt.UTC().Add(10 * time.Minute).Truncate(precision)
	if now.Before(end) {
		end = now
	}
	if start.Before(now.AddDate(0, 0, -retentionDays)) || !start.Before(end) {
		return time.Time{}, time.Time{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return start, end, nil
}

func tencentResizeAuditRequestMatches(parameters json.RawMessage, change provider.InstanceResize) bool {
	if len(parameters) > 0 && parameters[0] == '"' {
		var value string
		if json.Unmarshal(parameters, &value) != nil {
			return false
		}
		parameters = json.RawMessage(value)
	}
	var request struct {
		InstanceIds  []string
		InstanceType string
		ForceStop    *bool
	}
	return json.Unmarshal(parameters, &request) == nil && len(request.InstanceIds) == 1 &&
		request.InstanceIds[0] == change.ID && request.InstanceType == change.TargetType && request.ForceStop != nil && !*request.ForceStop
}
