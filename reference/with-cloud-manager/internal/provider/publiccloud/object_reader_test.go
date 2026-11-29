package publiccloud

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func TestObjectReadFailureClassifiesOnlyExplicitThrottleCodes(t *testing.T) {
	const slowDown = `<Error><Code>SlowDown</Code><Message>private vendor detail</Message></Error>`
	for _, test := range []struct {
		name, vendor, body string
		status             int
		kind               provider.FailureKind
		retry              time.Duration
	}{
		{"COS slowdown", provider.TencentCVM, slowDown, 503, provider.Throttled, 90 * time.Second},
		{"OBS slowdown", provider.HuaweiECS, slowDown, 503, provider.Throttled, 90 * time.Second},
		{"OSS total QPS", provider.AlibabaECS, `<Error xmlns="http://doc.oss-cn-hangzhou.aliyuncs.com"><Code>TotalQpsLimitExceeded</Code></Error>`, 503, provider.Throttled, 90 * time.Second},
		{"OSS concurrency", provider.AlibabaECS, `<Error><Code>ActiveRequestLimitExceeded</Code></Error>`, 503, provider.Throttled, 90 * time.Second},
		{"other vendor code", provider.TencentCVM, `<Error><Code>TotalQpsLimitExceeded</Code></Error>`, 503, provider.Transient, 90 * time.Second},
		{"plain 503", provider.TencentCVM, `<Error><Code>ServiceUnavailable</Code></Error>`, 503, provider.Transient, 90 * time.Second},
		{"missing body", provider.AlibabaECS, "", 503, provider.Transient, 90 * time.Second},
		{"multiple codes", provider.HuaweiECS, `<Error><Code>ServiceUnavailable</Code><Code>SlowDown</Code></Error>`, 503, provider.Transient, 90 * time.Second},
		{"trailing element", provider.TencentCVM, slowDown + `<Error/>`, 503, provider.Transient, 90 * time.Second},
		{"oversized body", provider.HuaweiECS, slowDown + strings.Repeat(" ", 16<<10), 503, provider.Transient, 90 * time.Second},
		{"HTTP 403", provider.HuaweiECS, slowDown, 403, provider.Unauthorized, 0},
		{"HTTP 429", provider.HuaweiECS, "", 429, provider.Throttled, 90 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := ObjectReader{client: &Client{name: test.vendor}}
			res := &http.Response{StatusCode: test.status, Header: http.Header{"Retry-After": {"90"}}, Body: io.NopCloser(strings.NewReader(test.body))}
			err := reader.readFailure(res)
			var failure *provider.Failure
			if !errors.As(err, &failure) || failure.Kind != test.kind || failure.RetryAfter != test.retry {
				t.Fatalf("wrong failure or retry hint: %#v (%v)", failure, err)
			}
			if strings.Contains(err.Error(), "private vendor detail") {
				t.Fatal("vendor response detail escaped the failure boundary")
			}
		})
	}
}
