package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

type WeComConfig struct {
	Key string `json:"key"`
}

func newWeComDestination(cfg Config) (Destination, error) {
	if cfg.SMTP != nil || cfg.Endpoint != "" || cfg.Secret != "" || !cfg.IncludeAlerts || cfg.IncludeChangeTickets ||
		cfg.IncludeAdmissions || cfg.AdmissionSchemaVersion != 0 || !publicID.MatchString(cfg.WeCom.Key) {
		return Destination{}, ErrBinding
	}
	return Destination{id: cfg.ID, tenant: cfg.Tenant, project: cfg.Project, includeAlerts: true, wecomKey: cfg.WeCom.Key,
		endpointHash: sha256.Sum256([]byte("wecom\x00" + cfg.WeCom.Key))}, nil
}

func (d Destination) sendWeCom(ctx context.Context, client *http.Client, c claim) settlement {
	var event struct {
		ID, Type, Tenant, Project, Rule string
		AlertID                         string    `json:"alert_id"`
		OccurredAt                      time.Time `json:"occurred_at"`
	}
	if len(c.body) > 64<<10 || json.Unmarshal(c.body, &event) != nil || !publicID.MatchString(event.ID) ||
		event.ID != c.id || event.Type != c.eventType || (event.Type != "project.alert.opened" && event.Type != "project.alert.resolved") ||
		event.Tenant != c.tenant || event.Project != c.project || !identifier.MatchString(event.Tenant) ||
		!identifier.MatchString(event.Project) || !identifier.MatchString(event.Rule) || !publicID.MatchString(event.AlertID) ||
		event.OccurredAt.IsZero() {
		return settlement{state: "failed", reason: "receiver_rejected"}
	}
	message := fmt.Sprintf("[Cloud Manager] %s\nProject: %s/%s\nRule: %s\nAlert: %s\nDelivery: %s\nTime: %s",
		event.Type, event.Tenant, event.Project, event.Rule, event.AlertID, event.ID, event.OccurredAt.UTC().Format(time.RFC3339))
	body, err := json.Marshal(map[string]any{"msgtype": "text", "text": map[string]string{"content": message}})
	if err != nil {
		return settlement{state: "failed", reason: "invalid_destination"}
	}
	endpoint := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?" + url.Values{"key": {d.wecomKey}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return settlement{state: "failed", reason: "invalid_destination"}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return failedDelivery(0, err, "", c.attempts)
	}
	const limit = 8192
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	err = errors.Join(err, resp.Body.Close())
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return failedDelivery(resp.StatusCode, err, resp.Header.Get("Retry-After"), c.attempts)
	}
	if err != nil {
		return failedDelivery(0, err, "", c.attempts)
	}
	var result struct {
		Code *int `json:"errcode"`
	}
	if len(raw) > limit || json.Unmarshal(raw, &result) != nil || result.Code == nil {
		return settlement{state: "failed", reason: "receiver_rejected", httpStatus: resp.StatusCode}
	}
	switch *result.Code {
	case 0:
		return settlement{state: "delivered", httpStatus: resp.StatusCode}
	case 45009:
		// 群机器人业务限流按一分钟窗口退避，沿用发布器重试上限。
		return failedDelivery(http.StatusTooManyRequests, nil, "60", c.attempts)
	default:
		return settlement{state: "failed", reason: "receiver_rejected", httpStatus: resp.StatusCode}
	}
}
