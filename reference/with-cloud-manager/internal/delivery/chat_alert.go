package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

type alertDeliveryEvent struct {
	ID, Type, Tenant, Project, Rule string
	AlertID                         string    `json:"alert_id"`
	OccurredAt                      time.Time `json:"occurred_at"`
}

func readAlertDeliveryEvent(c claim) (alertDeliveryEvent, bool) {
	var event alertDeliveryEvent
	if len(c.body) > 64<<10 || json.Unmarshal(c.body, &event) != nil || !publicID.MatchString(event.ID) ||
		event.ID != c.id || event.Type != c.eventType || (event.Type != "project.alert.opened" && event.Type != "project.alert.resolved") ||
		event.Tenant != c.tenant || event.Project != c.project || !identifier.MatchString(event.Tenant) ||
		!identifier.MatchString(event.Project) || !identifier.MatchString(event.Rule) || !publicID.MatchString(event.AlertID) ||
		event.OccurredAt.IsZero() {
		return alertDeliveryEvent{}, false
	}
	return event, true
}

func chatAlertMessage(c claim) (string, bool) {
	event, ok := readAlertDeliveryEvent(c)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("[Cloud Manager] %s\nProject: %s/%s\nRule: %s\nAlert: %s\nDelivery: %s\nTime: %s",
		event.Type, event.Tenant, event.Project, event.Rule, event.AlertID, event.ID, event.OccurredAt.UTC().Format(time.RFC3339)), true
}

func sendChatJSON(ctx context.Context, client *http.Client, c claim, endpoint string, headers http.Header, payload any, result any) (int, settlement) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, settlement{state: "failed", reason: "invalid_destination"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, settlement{state: "failed", reason: "invalid_destination"}
	}
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, failedDelivery(0, err, "", c.attempts)
	}
	const limit = 8192
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	err = errors.Join(err, resp.Body.Close())
	status := resp.StatusCode
	if err != nil {
		if status >= 200 && status < 300 {
			return status, failedDelivery(0, err, "", c.attempts)
		}
		return status, failedDelivery(status, err, resp.Header.Get("Retry-After"), c.attempts)
	}
	valid := len(raw) <= limit && json.Unmarshal(raw, result) == nil
	if status < 200 || status >= 300 {
		return status, failedDelivery(status, nil, resp.Header.Get("Retry-After"), c.attempts)
	}
	if !valid {
		return status, settlement{state: "failed", reason: "receiver_rejected", httpStatus: status}
	}
	return status, settlement{}
}
