package apitest

import (
	"encoding/json"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/delivery"
)

func TestAcceptanceDingTalkAlertDelivery(t *testing.T) {
	const secret = "fixture-ding-app-secret"
	const appKey = "ding-fixture"
	const robot = "ding-fixture-robot"
	const tokenHeader = "X-Acs-Dingtalk-Access-Token"
	var tokenRequests, expiredRequests atomic.Int32
	assertChatAlertDelivery(t, chatDeliveryFixture{
		channel: "dingtalk",
		host:    "api.dingtalk.com",
		secret:  secret,
		configure: func(cfg *delivery.Config, key string) {
			cfg.DingTalk = &delivery.DingTalkConfig{AppKey: appKey, AppSecret: secret, RobotCode: robot, OpenConversationID: key}
		},
		wrap: func(worker http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/v1.0/oauth2/accessToken":
					var input map[string]string
					if json.NewDecoder(r.Body).Decode(&input) != nil || input["appKey"] != appKey || input["appSecret"] != secret || r.Header.Get(tokenHeader) != "" {
						t.Error("invalid DingTalk token request")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					body := "{\"accessToken\":\"fixture-current\",\"expireIn\":7200}"
					if tokenRequests.Add(1) == 1 {
						body = "{\"accessToken\":\"fixture-expired\",\"expireIn\":7200}"
					}
					if _, err := io.WriteString(w, body); err != nil {
						t.Error(err)
					}
				case r.Header.Get(tokenHeader) == "fixture-expired":
					expiredRequests.Add(1)
					w.WriteHeader(http.StatusBadRequest)
					if _, err := io.WriteString(w, "{\"code\":\"InvalidAuthentication\"}"); err != nil {
						t.Error(err)
					}
				default:
					worker.ServeHTTP(w, r)
				}
			})
		},
		readMessage: func(r *http.Request) (string, bool) {
			var payload map[string]string
			if r.URL.Path != "/v1.0/robot/groupMessages/send" || r.URL.RawQuery != "" || r.Header.Get(tokenHeader) != "fixture-current" ||
				json.NewDecoder(r.Body).Decode(&payload) != nil || payload["robotCode"] != robot ||
				payload["openConversationId"] != chatFixtureKey || payload["msgKey"] != "sampleText" {
				return "", false
			}
			var params map[string]string
			err := json.Unmarshal([]byte(payload["msgParam"]), &params)
			return params["content"], err == nil
		},
		status: [3]int{400, 400, 200},
		replies: [3]string{
			"{\"code\":\"send.byToken.tooFast\"}",
			"{\"code\":\"invalid.openConversationId\",\"message\":\"" + secret + "\"}",
			"{\"processQueryKey\":\"fixture-accepted\"}",
		},
	})
	if tokenRequests.Load() != 2 || expiredRequests.Load() != 1 {
		t.Fatalf("token cache and refresh mismatch: fetches %d, expired calls %d", tokenRequests.Load(), expiredRequests.Load())
	}
}
