package cloudtest

import (
	"fmt"
	"io"
	"net/http"
	"testing"

	"with-cloud-manager/internal/provider"
)

const (
	fixtureLifecycleAbsent = iota
	fixtureLifecycleThrottled
	fixtureLifecycleActive
	fixtureLifecycleUnknownBucket
	fixtureLifecycleDenied
	fixtureLifecycleMalformed
)

const fixtureLifecyclePrivate = "fixture-lifecycle-private"

func (f *bucketFixture) serveBucketLifecycle(t *testing.T, w http.ResponseWriter, name string) {
	t.Helper()
	mode := f.lifecycleMode.Load()
	if mode == fixtureLifecycleThrottled && name == f.names[2] {
		w.Header().Set("Retry-After", "75")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	var body string
	switch mode {
	case fixtureLifecycleAbsent, fixtureLifecycleUnknownBucket:
		code := "NoSuchLifecycleConfiguration"
		if f.vendor == provider.AlibabaECS {
			code = "NoSuchLifecycle"
		}
		if mode == fixtureLifecycleUnknownBucket {
			code = "NoSuchBucket"
		}
		w.WriteHeader(http.StatusNotFound)
		body = fmt.Sprintf("<Error><Code>%s</Code><Message>%s</Message></Error>", code, fixtureLifecyclePrivate)
	case fixtureLifecycleDenied:
		w.WriteHeader(http.StatusForbidden)
		body = "<Error><Code>AccessDenied</Code><Message>" + fixtureLifecyclePrivate + "</Message></Error>"
	case fixtureLifecycleMalformed:
		body = "<LifecycleConfiguration><Rule><Status>Enabled</Status><Expiration><Days>garbled</Days></Expiration></Rule></LifecycleConfiguration>"
	case fixtureLifecycleThrottled, fixtureLifecycleActive:
		abort := "<AbortIncompleteMultipartUpload><DaysAfterInitiation>7</DaysAfterInitiation></AbortIncompleteMultipartUpload>"
		if f.vendor == provider.AlibabaECS {
			abort = "<AbortMultipartUpload><CreatedBeforeDate>2025-01-01T00:00:00.000Z</CreatedBeforeDate></AbortMultipartUpload>"
		}
		body = `<LifecycleConfiguration>
<Rule><ID>` + fixtureLifecyclePrivate + `</ID><Filter><Prefix>` + fixtureLifecyclePrivate + `</Prefix></Filter>
<Status>Enabled</Status><Expiration><Days>30</Days></Expiration>
<Transition><Days>7</Days><StorageClass>ARCHIVE</StorageClass></Transition>
<NoncurrentVersionTransition><NoncurrentDays>10</NoncurrentDays><StorageClass>ARCHIVE</StorageClass></NoncurrentVersionTransition>
` + abort + `</Rule>
<Rule><Status>Enabled</Status><Expiration><ExpiredObjectDeleteMarker>true</ExpiredObjectDeleteMarker></Expiration>
<NoncurrentVersionExpiration><NoncurrentDays>30</NoncurrentDays></NoncurrentVersionExpiration></Rule>
<Rule><Status>Disabled</Status><Expiration><Days>1</Days></Expiration></Rule>
</LifecycleConfiguration>`
	default:
		t.Error("未知生命周期测试模式")
		w.WriteHeader(http.StatusBadRequest)
	}
	if _, err := io.WriteString(w, body); err != nil {
		t.Error(err)
	}
}
