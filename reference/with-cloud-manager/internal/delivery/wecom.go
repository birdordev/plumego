package delivery

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/url"
)

type WeComConfig struct {
	Key string `json:"key"`
}

func newWeComDestination(cfg Config) (Destination, error) {
	if cfg.Feishu != nil || cfg.SMTP != nil || cfg.Endpoint != "" || cfg.Secret != "" || !cfg.IncludeAlerts || cfg.IncludeChangeTickets ||
		cfg.IncludeAdmissions || cfg.AdmissionSchemaVersion != 0 || !publicID.MatchString(cfg.WeCom.Key) {
		return Destination{}, ErrBinding
	}
	return Destination{id: cfg.ID, tenant: cfg.Tenant, project: cfg.Project, includeAlerts: true, wecomKey: cfg.WeCom.Key,
		endpointHash: sha256.Sum256([]byte("wecom\x00" + cfg.WeCom.Key))}, nil
}

func (d Destination) sendWeCom(ctx context.Context, client *http.Client, c claim) settlement {
	message, ok := chatAlertMessage(c)
	if !ok {
		return settlement{state: "failed", reason: "receiver_rejected"}
	}
	payload := map[string]any{"msgtype": "text", "text": map[string]string{"content": message}}
	endpoint := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?" + url.Values{"key": {d.wecomKey}}.Encode()
	var result struct {
		Code *int `json:"errcode"`
	}
	status, failure := sendChatJSON(ctx, client, c, endpoint, nil, payload, &result)
	if failure.state != "" {
		return failure
	}
	if result.Code == nil {
		return settlement{state: "failed", reason: "receiver_rejected", httpStatus: status}
	}
	switch *result.Code {
	case 0:
		return settlement{state: "delivered", httpStatus: status}
	case 45009:
		// 群机器人业务限流按一分钟窗口退避，沿用发布器重试上限。
		return failedDelivery(http.StatusTooManyRequests, nil, "60", c.attempts)
	default:
		return settlement{state: "failed", reason: "receiver_rejected", httpStatus: status}
	}
}
