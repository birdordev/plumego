package delivery

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type dingTalkTokenTransport func(*http.Request) (*http.Response, error)

func (f dingTalkTokenTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestDingTalkTokenCacheRefresh(t *testing.T) {
	d := dingTalkDestination{config: DingTalkConfig{AppKey: "fixture", AppSecret: "fixture-secret"}, gate: make(chan struct{}, 1)}
	var fetched atomic.Int32
	client := &http.Client{Transport: dingTalkTokenTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || req.URL.Host != "api.dingtalk.com" || req.URL.Path != "/v1.0/oauth2/accessToken" {
			t.Error("unexpected token endpoint")
		}
		if err := req.Body.Close(); err != nil {
			t.Error(err)
		}
		body := fmt.Sprintf("{\"accessToken\":\"fixture-%d\",\"expireIn\":7200}", fetched.Add(1))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	read := func() *dingTalkToken {
		token, result := d.accessToken(t.Context(), client, claim{attempts: 1}, nil)
		if result.state != "" || token == nil {
			t.Errorf("token acquisition failed: %+v", result)
		}
		return token
	}
	old := read()
	if old == nil {
		return
	}
	if again := read(); again != old {
		t.Fatal("fresh token was fetched again")
	}
	old.refreshAt = time.Now().Add(-time.Second)
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if refreshed := read(); refreshed == old {
				t.Error("expired cache entry was returned")
			}
		})
	}
	group.Wait()
	if requests := fetched.Load(); requests != 2 {
		t.Fatalf("expected one shared refresh, requests=%d", requests)
	}
}
