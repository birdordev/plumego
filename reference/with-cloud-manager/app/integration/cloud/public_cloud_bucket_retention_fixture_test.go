package cloudtest

import (
	"fmt"
	"io"
	"net/http"
	"testing"

	"with-cloud-manager/internal/provider"
)

const (
	fixtureRetentionAbsent = iota
	fixtureRetentionThrottled
	fixtureRetentionDefault
	fixtureRetentionUnknownBucket
	fixtureRetentionDenied
	fixtureRetentionUnavailable
	fixtureRetentionNoDefault
	fixtureRetentionBucketPending
	fixtureRetentionBucketLocked
	fixtureRetentionMalformed
	fixtureRetentionBucketDenied
)

const fixtureRetentionPrivate = "fixture-worm-private"

func (f *bucketFixture) serveBucketRetention(t *testing.T, w http.ResponseWriter, name, query string) {
	t.Helper()
	mode := f.retentionMode.Load()
	if query == "worm" {
		switch mode {
		case fixtureRetentionBucketDenied:
			writeFixtureRetentionError(t, w, http.StatusForbidden, "AccessDenied")
		case fixtureRetentionBucketPending, fixtureRetentionBucketLocked:
			state := "InProgress"
			if mode == fixtureRetentionBucketLocked {
				state = "Locked"
			}
			_, err := fmt.Fprintf(w, "<WormConfiguration><WormId>%s</WormId><State>%s</State><RetentionPeriodInDays>90</RetentionPeriodInDays><CreationDate>2025-01-01T00:00:00</CreationDate></WormConfiguration>",
				fixtureRetentionPrivate, state)
			if err != nil {
				t.Error(err)
			}
		default:
			writeFixtureRetentionError(t, w, http.StatusNotFound, "NoSuchWORMConfiguration")
		}
		return
	}
	if query == "objectWorm" {
		f.objectWormReads.Add(1)
	}
	if mode == fixtureRetentionThrottled && name == f.names[2] {
		w.Header().Set("Retry-After", "75")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	switch mode {
	case fixtureRetentionAbsent:
		switch f.vendor {
		case provider.TencentCVM:
			writeFixtureRetentionError(t, w, http.StatusNotFound, "NoSuchObjectLockConfiguration")
		case provider.AlibabaECS:
			writeFixtureRetentionError(t, w, http.StatusNotFound, "NoSuchObjectWormConfiguration")
		case provider.HuaweiECS:
			writeFixtureRetentionError(t, w, http.StatusBadRequest, "InvalidRequest")
		}
	case fixtureRetentionUnknownBucket:
		writeFixtureRetentionError(t, w, http.StatusNotFound, "NoSuchBucket")
	case fixtureRetentionDenied:
		writeFixtureRetentionError(t, w, http.StatusForbidden, "AccessDenied")
	case fixtureRetentionUnavailable:
		writeFixtureRetentionError(t, w, http.StatusBadRequest, "InvalidArgument")
	case fixtureRetentionMalformed:
		if _, err := io.WriteString(w, "<UnknownConfiguration/>"); err != nil {
			t.Error(err)
		}
	case fixtureRetentionDefault, fixtureRetentionNoDefault, fixtureRetentionThrottled:
		root, flag := "ObjectLockConfiguration", "ObjectLockEnabled"
		if query == "objectWorm" {
			root, flag = "ObjectWormConfiguration", "ObjectWormEnabled"
		}
		var rule string
		if mode != fixtureRetentionNoDefault {
			period := "<Days>30</Days>"
			if query == "objectWorm" || f.vendor == provider.HuaweiECS {
				period = "<Years>2</Years>"
			}
			rule = "<Rule><DefaultRetention><Mode>COMPLIANCE</Mode>" + period + "</DefaultRetention></Rule>"
		}
		if _, err := fmt.Fprintf(w, "<%s><%s>Enabled</%s>%s</%s>", root, flag, flag, rule, root); err != nil {
			t.Error(err)
		}
	default:
		t.Error("未知对象保留测试模式")
		w.WriteHeader(http.StatusBadRequest)
	}
}

func writeFixtureRetentionError(t *testing.T, w http.ResponseWriter, status int, code string) {
	t.Helper()
	w.WriteHeader(status)
	if _, err := io.WriteString(w, "<Error><Code>"+code+"</Code><Message>"+fixtureRetentionPrivate+"</Message></Error>"); err != nil {
		t.Error(err)
	}
}
