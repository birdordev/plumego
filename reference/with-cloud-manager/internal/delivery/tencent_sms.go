package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"with-cloud-manager/internal/provider/tc3"
)

const smsUnconfirmed = "sms_unconfirmed"

var smsCredential = regexp.MustCompile(`^[!-~]+$`)
var smsPhone = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
var smsNumericID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

type TencentSMSConfig struct {
	SecretID           string `json:"secret_id"`
	SecretKey          string `json:"secret_key"`
	SecurityToken      string `json:"security_token,omitempty"`
	Region             string `json:"region"`
	SDKAppID           string `json:"sdk_app_id"`
	SignName           string `json:"sign_name,omitempty"`
	PhoneNumber        string `json:"phone_number"`
	OpenedTemplateID   string `json:"opened_template_id"`
	ResolvedTemplateID string `json:"resolved_template_id"`
}

func newTencentSMSDestination(cfg Config) (Destination, error) {
	d := *cfg.TencentSMS
	if cfg.WeCom != nil || cfg.Feishu != nil || cfg.DingTalk != nil || cfg.SMTP != nil || cfg.Endpoint != "" || cfg.Secret != "" ||
		!cfg.IncludeAlerts || cfg.IncludeChangeTickets || cfg.IncludeAdmissions || cfg.AdmissionSchemaVersion != 0 ||
		!identifier.MatchString(d.SecretID) || len(d.SecretKey) > 128 || !smsCredential.MatchString(d.SecretKey) ||
		len(d.SecurityToken) > 4096 || d.SecurityToken != "" && !smsCredential.MatchString(d.SecurityToken) ||
		!identifier.MatchString(d.Region) || !smsNumericID.MatchString(d.SDKAppID) || !smsPhone.MatchString(d.PhoneNumber) ||
		!smsNumericID.MatchString(d.OpenedTemplateID) || !smsNumericID.MatchString(d.ResolvedTemplateID) ||
		d.OpenedTemplateID == d.ResolvedTemplateID || len(d.SignName) > 96 || !utf8.ValidString(d.SignName) ||
		d.SignName != strings.TrimSpace(d.SignName) || strings.ContainsFunc(d.SignName, unicode.IsControl) ||
		strings.HasPrefix(d.PhoneNumber, "+86") && d.SignName == "" {
		return Destination{}, ErrBinding
	}
	identity := strings.Join([]string{"tencent_sms", d.Region, d.SDKAppID, d.PhoneNumber, d.SignName,
		d.OpenedTemplateID, d.ResolvedTemplateID}, "\x00")
	return Destination{id: cfg.ID, tenant: cfg.Tenant, project: cfg.Project, includeAlerts: true,
		tencentSMS: &d, endpointHash: sha256.Sum256([]byte(identity))}, nil
}

type smsReceipt struct {
	Error     *struct{ Code string }
	RequestID string `json:"RequestId"`
	Statuses  []struct {
		Code, SerialNo, PhoneNumber, SessionContext string
	} `json:"SendStatusSet"`
}

// send 的第二个结果表示有明确证据证明本次没有下发短信。
func (s TencentSMSConfig) send(ctx context.Context, client *http.Client, c claim) (settlement, bool) {
	event, ok := readAlertDeliveryEvent(c)
	if !ok {
		return settlement{state: "failed", reason: "receiver_rejected"}, true
	}
	template := s.OpenedTemplateID
	if event.Type == "project.alert.resolved" {
		template = s.ResolvedTemplateID
	}
	body, err := json.Marshal(struct {
		PhoneNumberSet   []string
		SmsSdkAppId      string
		SignName         string `json:"SignName,omitempty"`
		TemplateId       string
		TemplateParamSet []string
		SessionContext   string
	}{[]string{s.PhoneNumber}, s.SDKAppID, s.SignName, template,
		[]string{event.AlertID[len(event.AlertID)-6:]}, c.id})
	if err != nil {
		return settlement{state: "failed", reason: "invalid_destination"}, true
	}
	req, err := tc3.NewJSONRequest(ctx, "sms", s.Region, "SendSms", "2021-01-11", body,
		tc3.Credentials{ID: s.SecretID, Key: s.SecretKey, Token: s.SecurityToken}, time.Now(), "")
	if err != nil {
		return settlement{state: "failed", reason: "invalid_destination"}, true
	}
	req.GetBody = nil
	resp, err := client.Do(req)
	if err != nil {
		return settlement{state: "failed", reason: smsUnconfirmed}, false
	}
	const limit = 8192
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	err = errors.Join(err, resp.Body.Close())
	status := resp.StatusCode
	if status == http.StatusTooManyRequests {
		return failedDelivery(status, nil, resp.Header.Get("Retry-After"), c.attempts), true
	}
	uncertain := settlement{state: "failed", reason: smsUnconfirmed, httpStatus: status}
	if err != nil || len(data) > limit || status >= 500 || status == http.StatusRequestTimeout {
		return uncertain, false
	}
	if status >= 400 && status < 500 {
		return settlement{state: "failed", reason: "receiver_rejected", httpStatus: status}, true
	}
	var envelope struct{ Response *smsReceipt }
	if status != http.StatusOK || json.Unmarshal(data, &envelope) != nil || envelope.Response == nil ||
		!publicID.MatchString(envelope.Response.RequestID) {
		return uncertain, false
	}
	r := envelope.Response
	if r.Error != nil && len(r.Statuses) == 0 {
		return smsRejection(r.Error.Code, c, status)
	}
	if r.Error != nil || len(r.Statuses) != 1 {
		return uncertain, false
	}
	receipt := r.Statuses[0]
	if receipt.PhoneNumber != s.PhoneNumber || receipt.SessionContext != c.id {
		return uncertain, false
	}
	if receipt.Code == "Ok" && strings.TrimSpace(receipt.SerialNo) != "" {
		return settlement{state: "delivered", httpStatus: status}, false
	}
	if receipt.SerialNo != "" {
		return uncertain, false
	}
	return smsRejection(receipt.Code, c, status)
}

func smsRejection(code string, c claim, status int) (settlement, bool) {
	switch code {
	case "RequestLimitExceeded", "LimitExceeded.PhoneNumberThirtySecondLimit", "LimitExceeded.GlobalSmsSendingRateLimit":
		return failedDelivery(http.StatusTooManyRequests, nil, "60", c.attempts), true
	}
	switch root, _, _ := strings.Cut(code, "."); root {
	case "AuthFailure", "UnauthorizedOperation", "InvalidParameter", "InvalidParameterValue", "MissingParameter", "LimitExceeded":
		return settlement{state: "failed", reason: "receiver_rejected", httpStatus: status}, true
	}
	if code == "FailedOperation.TemplateParamSetNotMatchApprovedTemplate" {
		return settlement{state: "failed", reason: "receiver_rejected", httpStatus: status}, true
	}
	return settlement{state: "failed", reason: smsUnconfirmed, httpStatus: status}, false
}
