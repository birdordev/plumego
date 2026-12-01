package cloudtest

import (
	"net/http"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

func (f *dnsFixture) redirectMailTarget(active bool) {
	if active {
		target := "outside.example.net"
		f.loopTarget.Store(&target)
	} else {
		f.loopTarget.Store(nil)
	}
}

func assertDNSDependencyConflict(t *testing.T, setConflict func(bool), refresh func() time.Time,
	submit func(string, time.Time, int) operations.Operation, awaitFailed func(operations.Operation)) time.Time {
	t.Helper()
	defer setConflict(false)
	setConflict(true)
	submit("snapshot-dependency-conflict", refresh(), http.StatusConflict)
	setConflict(false)
	observed := refresh()
	queued := submit("remote-dependency-conflict", observed, http.StatusAccepted)
	setConflict(true)
	awaitFailed(queued)
	return observed
}
