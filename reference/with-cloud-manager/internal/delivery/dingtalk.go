package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const dingTalkAPI = "https://api.dingtalk.com"

var dingTalkID = regexp.MustCompile("^[A-Za-z0-9_=-]{1,256}$")
var dingTalkCredential = regexp.MustCompile("^[!-~]+$")

type DingTalkConfig struct {
	AppKey             string `json:"app_key"`
	AppSecret          string `json:"app_secret"`
	RobotCode          string `json:"robot_code"`
	OpenConversationID string `json:"open_conversation_id"`
}

type dingTalkDestination struct {
	config DingTalkConfig
	gate   chan struct{}
	token  *dingTalkToken
}

type dingTalkToken struct {
	value     string
	refreshAt time.Time
}

func newDingTalkDestination(cfg Config) (Destination, error) {
	d := *cfg.DingTalk
	if cfg.WeCom != nil || cfg.Feishu != nil || cfg.SMTP != nil || cfg.Endpoint != "" || cfg.Secret != "" ||
		!cfg.IncludeAlerts || cfg.IncludeChangeTickets || cfg.IncludeAdmissions || cfg.AdmissionSchemaVersion != 0 ||
		!dingTalkID.MatchString(d.AppKey) || len(d.AppSecret) > 1024 || !dingTalkCredential.MatchString(d.AppSecret) ||
		!dingTalkID.MatchString(d.RobotCode) || !dingTalkID.MatchString(d.OpenConversationID) {
		return Destination{}, ErrBinding
	}
	identity := strings.Join([]string{"dingtalk", d.AppKey, d.RobotCode, d.OpenConversationID}, "\x00")
	return Destination{id: cfg.ID, tenant: cfg.Tenant, project: cfg.Project, includeAlerts: true,
		dingTalk:     &dingTalkDestination{config: d, gate: make(chan struct{}, 1)},
		endpointHash: sha256.Sum256([]byte(identity))}, nil
}

func (d *dingTalkDestination) send(ctx context.Context, client *http.Client, c claim) settlement {
	message, ok := chatAlertMessage(c)
	if !ok {
		return settlement{state: "failed", reason: "receiver_rejected"}
	}
	params, err := json.Marshal(map[string]string{"content": message})
	if err != nil {
		return settlement{state: "failed", reason: "invalid_destination"}
	}
	payload := map[string]string{"msgKey": "sampleText", "msgParam": string(params),
		"robotCode": d.config.RobotCode, "openConversationId": d.config.OpenConversationID}
	var rejected *dingTalkToken
	var rejectedStatus int
	for range 2 {
		token, failure := d.accessToken(ctx, client, c, rejected)
		if failure.state != "" {
			return failure
		}
		var reply struct {
			Code            string `json:"code"`
			ProcessQueryKey string `json:"processQueryKey"`
		}
		status, failure := sendChatJSON(ctx, client, c, dingTalkAPI+"/v1.0/robot/groupMessages/send",
			http.Header{"X-Acs-Dingtalk-Access-Token": {token.value}}, payload, &reply)
		switch {
		case status == http.StatusUnauthorized || status == http.StatusBadRequest &&
			(reply.Code == "InvalidAuthentication" || reply.Code == "token.notExisted"):
			rejected = token
			rejectedStatus = status
		case status == http.StatusBadRequest && reply.Code == "send.byToken.tooFast",
			status == http.StatusForbidden && reply.Code == "Forbidden.AccessDenied.QpsLimitForApi":
			return failedDelivery(http.StatusTooManyRequests, nil, "60", c.attempts)
		case failure.state != "":
			return failure
		case reply.Code == "" && strings.TrimSpace(reply.ProcessQueryKey) != "":
			return settlement{state: "delivered", httpStatus: status}
		default:
			return settlement{state: "failed", reason: "receiver_rejected", httpStatus: status}
		}
	}
	// 两次明确拒绝后，本条投递终止，同时清除仍被缓存的旧令牌。
	select {
	case d.gate <- struct{}{}:
		if d.token == rejected {
			d.token = nil
		}
		<-d.gate
	case <-ctx.Done():
		return failedDelivery(0, ctx.Err(), "", c.attempts)
	}
	return settlement{state: "failed", reason: "receiver_rejected", httpStatus: rejectedStatus}
}

func (d *dingTalkDestination) accessToken(ctx context.Context, client *http.Client, c claim, rejected *dingTalkToken) (*dingTalkToken, settlement) {
	select {
	case d.gate <- struct{}{}:
		defer func() { <-d.gate }()
	case <-ctx.Done():
		return nil, failedDelivery(0, ctx.Err(), "", c.attempts)
	}
	now := time.Now()
	if d.token != nil && d.token != rejected && now.Before(d.token.refreshAt) {
		return d.token, settlement{}
	}
	d.token = nil
	var reply struct {
		AccessToken string `json:"accessToken"`
		ExpireIn    int64  `json:"expireIn"`
	}
	status, failure := sendChatJSON(ctx, client, c, dingTalkAPI+"/v1.0/oauth2/accessToken", nil,
		map[string]string{"appKey": d.config.AppKey, "appSecret": d.config.AppSecret}, &reply)
	if failure.state != "" {
		return nil, failure
	}
	if len(reply.AccessToken) > 1024 || !dingTalkCredential.MatchString(reply.AccessToken) || reply.ExpireIn <= 0 {
		return nil, settlement{state: "failed", reason: "receiver_rejected", httpStatus: status}
	}
	ttl := time.Duration(min(reply.ExpireIn, 7200)) * time.Second
	d.token = &dingTalkToken{value: reply.AccessToken, refreshAt: now.Add(ttl - min(30*time.Second, ttl/10))}
	return d.token, settlement{}
}
