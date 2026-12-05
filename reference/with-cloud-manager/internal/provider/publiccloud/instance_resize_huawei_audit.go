package publiccloud

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"time"

	"with-cloud-manager/internal/provider"
)

const (
	huaweiResizeTracePageSize = 50
	huaweiResizeTraceMaxPages = 4
)

type huaweiResizeTrace struct {
	ID                string      `json:"trace_id"`
	RequestID         string      `json:"request_id"`
	ResourceID        string      `json:"resource_id"`
	ResourceAccountID string      `json:"resource_account_id"`
	ResourceType      string      `json:"resource_type"`
	ServiceType       string      `json:"service_type"`
	Name              string      `json:"trace_name"`
	Type              string      `json:"trace_type"`
	Rating            string      `json:"trace_rating"`
	Code              json.Number `json:"code"`
	ReadOnly          bool        `json:"read_only"`
	Time              int64       `json:"time"`
	Request           string      `json:"request"`
	Response          string      `json:"response"`
	User              struct {
		AccountID string `json:"account_id"`
		Domain    struct{ ID string }
	}
}

func (c *Client) observeHuaweiInstanceResize(ctx context.Context, region string, change provider.InstanceResize, evidence provider.InstanceResizeEvidence) (provider.InstanceResizeObservation, error) {
	receipt := evidence.RequestID
	if receipt == "" {
		job, err := c.huaweiResizeTraceJob(ctx, region, change, evidence)
		if err != nil || job == "" {
			return provider.InstanceResizeObservation{Result: provider.ActionPending}, err
		}
		receipt = job
	}
	result, err := c.observeHuaweiJob(ctx, region, change.ID, receipt, huaweiResizeInstanceJob, huaweiResizeInstanceJob)
	if err != nil || result != provider.ActionSucceeded {
		return provider.InstanceResizeObservation{Result: result}, err
	}
	row, err := c.describeHuaweiInstance(ctx, region, change.ID)
	if err != nil {
		return provider.InstanceResizeObservation{}, err
	}
	if row.Flavor.ID == change.TargetType && row.TaskState == "" && row.Locked != nil && !*row.Locked &&
		row.Status == provider.InstanceStoppedState(c.name) && row.Metadata.ChargingMode == "0" {
		return provider.InstanceResizeObservation{Result: provider.ActionSucceeded, State: row.Status,
			RequestID: receipt, RecoveredFromAudit: evidence.RequestID == ""}, nil
	}
	return provider.InstanceResizeObservation{Result: provider.ActionPending}, nil
}

func (c *Client) huaweiResizeTraceJob(ctx context.Context, region string, change provider.InstanceResize, evidence provider.InstanceResizeEvidence) (string, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if !resourceID.MatchString(evidence.TraceRequestID) || evidence.TraceAcceptedAt.IsZero() {
		return "", invalid
	}
	start, end, err := instanceResizeAuditWindow(evidence.TraceAcceptedAt, time.Now(), 7, time.Millisecond)
	if err != nil {
		return "", err
	}
	query := url.Values{
		"trace_type": {"system"}, "service_type": {"ECS"}, "resource_type": {"ecs"}, "resource_id": {change.ID},
		"trace_name": {huaweiResizeInstanceJob}, "limit": {strconv.Itoa(huaweiResizeTracePageSize)},
		"from": {strconv.FormatInt(start.UnixMilli(), 10)}, "to": {strconv.FormatInt(end.UnixMilli(), 10)},
	}
	endpoint := url.URL{Scheme: "https", Host: "cts." + region + ".myhuaweicloud.com", Path: "/v3/" + c.profile.ProjectID + "/traces"}
	seen := make(map[string]struct{}, huaweiResizeTraceMaxPages)
	var job string
	for range huaweiResizeTraceMaxPages {
		var page struct {
			Traces   []huaweiResizeTrace
			Metadata *struct {
				Count  *int
				Marker string
			} `json:"meta_data"`
		}
		endpoint.RawQuery = query.Encode()
		if err := c.readHuawei(ctx, endpoint, &page); err != nil {
			return "", err
		}
		if page.Metadata == nil || len(page.Traces) > huaweiResizeTracePageSize ||
			(page.Metadata.Count != nil && *page.Metadata.Count != len(page.Traces)) {
			return "", invalid
		}
		for _, event := range page.Traces {
			if event.RequestID != evidence.TraceRequestID {
				continue
			}
			if job != "" {
				return "", invalid
			}
			job = event.resizeJob(c.profile.AccountID, change, start, end)
			if job == "" {
				return "", invalid
			}
		}
		marker := page.Metadata.Marker
		if marker == "" {
			return job, nil
		}
		if !resourceID.MatchString(marker) || len(page.Traces) == 0 || page.Traces[len(page.Traces)-1].ID != marker {
			return "", invalid
		}
		if _, duplicate := seen[marker]; duplicate {
			return "", invalid
		}
		seen[marker] = struct{}{}
		query.Set("next", marker)
	}
	return "", invalid
}

func (event huaweiResizeTrace) resizeJob(account string, change provider.InstanceResize, start, end time.Time) string {
	actor := event.User.AccountID
	if actor == "" {
		actor = event.User.Domain.ID
	}
	if event.ResourceID != change.ID || event.ServiceType != "ECS" || event.ResourceType != "ecs" ||
		event.Name != huaweiResizeInstanceJob || event.Type != "ApiCall" || event.Rating != "normal" || event.Code != "202" || event.ReadOnly ||
		event.Time < start.UnixMilli() || event.Time > end.UnixMilli() ||
		(event.ResourceAccountID != "" && event.ResourceAccountID != account) || actor != account ||
		(event.User.Domain.ID != "" && event.User.Domain.ID != account) {
		return ""
	}
	var request struct {
		Resize struct {
			Flavor     string          `json:"flavorRef"`
			Mode       string          `json:"mode"`
			CPUOptions json.RawMessage `json:"cpu_options"`
		}
		DryRun bool `json:"dry_run"`
	}
	var reply huaweiResizeReply
	if json.Unmarshal([]byte(event.Request), &request) != nil || request.Resize.Flavor != change.TargetType ||
		request.Resize.Mode != "" || len(request.Resize.CPUOptions) != 0 || request.DryRun ||
		json.Unmarshal([]byte(event.Response), &reply) != nil || reply.OrderID != "" || !resourceID.MatchString(reply.JobID) {
		return ""
	}
	return reply.JobID
}
