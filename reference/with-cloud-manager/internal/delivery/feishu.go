package delivery

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type FeishuConfig struct {
	Key           string `json:"key"`
	SigningSecret string `json:"signing_secret,omitempty"`
}

func newFeishuDestination(cfg Config) (Destination, error) {
	channel := *cfg.Feishu
	if cfg.WeCom != nil || cfg.SMTP != nil || cfg.Endpoint != "" || cfg.Secret != "" ||
		!cfg.IncludeAlerts || cfg.IncludeChangeTickets || cfg.IncludeAdmissions || cfg.AdmissionSchemaVersion != 0 ||
		!publicID.MatchString(channel.Key) || len(channel.SigningSecret) > 512 ||
		strings.TrimSpace(channel.SigningSecret) != channel.SigningSecret || strings.ContainsAny(channel.SigningSecret, "\x00\r\n") {
		return Destination{}, ErrBinding
	}
	return Destination{id: cfg.ID, tenant: cfg.Tenant, project: cfg.Project, includeAlerts: true, feishu: &channel,
		endpointHash: sha256.Sum256([]byte("feishu\x00" + channel.Key))}, nil
}

func (d FeishuConfig) send(ctx context.Context, client *http.Client, c claim) settlement {
	message, ok := chatAlertMessage(c)
	if !ok {
		return settlement{state: "failed", reason: "receiver_rejected"}
	}
	payload := map[string]any{"msg_type": "text", "content": map[string]string{"text": message}}
	if d.SigningSecret != "" {
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		// 飞书以时间戳和密钥组成 HMAC 密钥，签名正文为空。
		mac := hmac.New(sha256.New, []byte(timestamp+"\n"+d.SigningSecret))
		payload["timestamp"], payload["sign"] = timestamp, base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	var result struct {
		Code *int `json:"code"`
	}
	endpoint := "https://open.feishu.cn/open-apis/bot/v2/hook/" + d.Key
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
	case 11232:
		return failedDelivery(http.StatusTooManyRequests, nil, "60", c.attempts)
	default:
		return settlement{state: "failed", reason: "receiver_rejected", httpStatus: status}
	}
}
