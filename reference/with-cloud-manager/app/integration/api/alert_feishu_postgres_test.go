package apitest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"with-cloud-manager/internal/delivery"
)

func TestAcceptanceFeishuAlertDelivery(t *testing.T) {
	const secret = "test-only-feishu-signature-key"
	assertChatAlertDelivery(t, chatDeliveryFixture{
		channel: "feishu",
		host:    "open.feishu.cn",
		secret:  secret,
		configure: func(cfg *delivery.Config, key string) {
			cfg.Feishu = &delivery.FeishuConfig{Key: key, SigningSecret: secret}
		},
		readMessage: func(r *http.Request) (string, bool) {
			var body struct {
				Timestamp, Sign string
				Kind            string `json:"msg_type"`
				Content         struct{ Text string }
			}
			if r.URL.Path != "/open-apis/bot/v2/hook/"+chatFixtureKey || r.URL.RawQuery != "" ||
				json.NewDecoder(r.Body).Decode(&body) != nil || body.Kind != "text" {
				return "", false
			}
			seconds, err := strconv.ParseInt(body.Timestamp, 10, 64)
			skew := time.Since(time.Unix(seconds, 0))
			if err != nil || skew < -5*time.Second || skew > time.Minute {
				return "", false
			}
			signature, err := base64.StdEncoding.DecodeString(body.Sign)
			mac := hmac.New(sha256.New, []byte(body.Timestamp+"\n"+secret))
			return body.Content.Text, err == nil && hmac.Equal(signature, mac.Sum(nil))
		},
		replies: [3]string{
			"{\"code\":11232}",
			"{\"code\":19021,\"StatusCode\":0,\"msg\":\"" + secret + "\"}",
			"{\"code\":0}",
		},
	})
}
