package publiccloud

import (
	"context"
	"encoding/json"
	"net/url"
	"time"

	"with-cloud-manager/internal/provider"
)

const (
	alibabaResizeAuditPageSize = 50
	alibabaResizeAuditMaxPages = 4
)

type alibabaResizeAuditEvent struct {
	RequestID    string                     `json:"requestId"`
	Name         string                     `json:"eventName"`
	Region       string                     `json:"acsRegion"`
	Time         time.Time                  `json:"eventTime"`
	EventType    string                     `json:"eventType"`
	EventRW      string                     `json:"eventRW"`
	Service      string                     `json:"serviceName"`
	APIVersion   string                     `json:"apiVersion"`
	ErrorCode    string                     `json:"errorCode"`
	UserIdentity struct{ AccountID string } `json:"userIdentity"`
	Response     struct{ RequestID string } `json:"responseElements"`
	Request      struct {
		ClientToken, InstanceID, InstanceType string
		Async, AllowMigrateAcrossZone         json.RawMessage
	} `json:"requestParameters"`
}

func (c *Client) observeAlibabaInstanceResize(ctx context.Context, region string, change provider.InstanceResize, evidence provider.InstanceResizeEvidence) (provider.InstanceResizeObservation, error) {
	receipt := evidence.RequestID
	if receipt == "" && (evidence.AuditMarker == "" || evidence.DispatchedAt.IsZero()) {
		return provider.InstanceResizeObservation{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	row, err := c.describeAlibabaInstance(ctx, region, change.ID)
	if err != nil {
		return provider.InstanceResizeObservation{}, err
	}
	pending := provider.InstanceResizeObservation{Result: provider.ActionPending}
	if row.InstanceType != change.TargetType || row.Status != provider.InstanceStoppedState(c.name) ||
		row.StoppedMode != "KeepCharging" || row.InstanceChargeType != "PostPaid" || row.SpotStrategy != "NoSpot" ||
		row.OperationLocks.LockReason == nil || len(row.OperationLocks.LockReason) != 0 {
		return pending, nil
	}
	if receipt == "" {
		receipt, err = c.alibabaResizeAuditReceipt(ctx, region, change, evidence)
		if err != nil || receipt == "" {
			return pending, err
		}
	}
	return provider.InstanceResizeObservation{Result: provider.ActionSucceeded, State: row.Status,
		RequestID: receipt, RecoveredFromAudit: evidence.RequestID == ""}, nil
}

func (c *Client) alibabaResizeAuditReceipt(ctx context.Context, region string, change provider.InstanceResize, evidence provider.InstanceResizeEvidence) (string, error) {
	start, end, err := instanceResizeAuditWindow(evidence.DispatchedAt, time.Now(), 90, time.Second)
	if err != nil {
		return "", err
	}
	query := url.Values{
		"StartTime": {start.Format(time.RFC3339)}, "EndTime": {end.Format(time.RFC3339)}, "MaxResults": {"50"},
		"LookupAttribute.1.Key": {"ServiceName"}, "LookupAttribute.1.Value": {"Ecs"},
		"LookupAttribute.2.Key": {"ResourceName"}, "LookupAttribute.2.Value": {change.ID},
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	seenCursors := make(map[string]struct{}, alibabaResizeAuditMaxPages)
	var receipt string
	for range alibabaResizeAuditMaxPages {
		var page struct {
			Code, NextToken string
			Events          []alibabaResizeAuditEvent
		}
		if err := c.alibaba(ctx, "actiontrail."+region+".aliyuncs.com", "LookupEvents", "2020-07-06", query, &page); err != nil {
			return "", err
		}
		if page.Code != "" {
			return "", c.codeFailure(page.Code)
		}
		if len(page.Events) > alibabaResizeAuditPageSize || len(page.NextToken) > 4096 || (len(page.Events) == 0 && page.NextToken != "") {
			return "", invalid
		}
		for _, event := range page.Events {
			if event.Request.ClientToken != evidence.AuditMarker {
				continue
			}
			if receipt != "" || !event.confirms(region, c.identity, change, start, end) {
				return "", invalid
			}
			receipt = event.RequestID
		}
		if page.NextToken == "" {
			return receipt, nil
		}
		if _, seen := seenCursors[page.NextToken]; seen {
			return "", invalid
		}
		seenCursors[page.NextToken] = struct{}{}
		query.Set("NextToken", page.NextToken)
	}
	return "", invalid
}

func (event alibabaResizeAuditEvent) confirms(region, account string, change provider.InstanceResize, start, end time.Time) bool {
	return resourceID.MatchString(event.RequestID) && event.Response.RequestID == event.RequestID && event.ErrorCode == "" &&
		event.EventType == "ApiCall" && event.EventRW == "Write" && event.Service == "Ecs" &&
		event.Name == alibabaResizeInstanceAction && event.APIVersion == "2014-05-26" &&
		event.Region == region && event.UserIdentity.AccountID == account && !event.Time.Before(start) && !event.Time.After(end) &&
		event.Request.InstanceID == change.ID && event.Request.InstanceType == change.TargetType &&
		alibabaAuditFlagDisabled(event.Request.Async) && alibabaAuditFlagDisabled(event.Request.AllowMigrateAcrossZone)
}

func alibabaAuditFlagDisabled(raw json.RawMessage) bool {
	return len(raw) == 0 || string(raw) == "false" || string(raw) == `"false"`
}
