package cloudtest

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type workerLossProvider struct {
	primary, other         *powerFixture
	firstEffect            chan struct{}
	otherEffect            chan struct{}
	recoveryRead           chan struct{}
	releaseMissingResponse func()
	releaseRecoveryRead    func()
	killed                 atomic.Bool
	firstEffectAt          time.Time
	otherEffectAt          time.Time
	recoveryReadAt         time.Time
}

func newWorkerLossProvider(t *testing.T, target rolloutPowerTarget) (*workerLossProvider, http.Handler) {
	t.Helper()
	g := &workerLossProvider{primary: target.fixture(), other: target.fixture(),
		firstEffect: make(chan struct{}), otherEffect: make(chan struct{}), recoveryRead: make(chan struct{})}
	g.other.instance = target.parked
	missingResponse, recoveryRead := make(chan struct{}), make(chan struct{})
	g.releaseMissingResponse = sync.OnceFunc(func() { close(missingResponse) })
	g.releaseRecoveryRead = sync.OnceFunc(func() { close(recoveryRead) })
	signalPrimary := sync.OnceFunc(func() {
		g.firstEffectAt = time.Now().UTC().Truncate(time.Microsecond)
		close(g.firstEffect)
	})
	signalOther := sync.OnceFunc(func() {
		g.otherEffectAt = time.Now().UTC().Truncate(time.Microsecond)
		close(g.otherEffect)
	})
	var recoverySeen atomic.Bool
	return g, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error("read fixture request: ", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		response := httptest.NewRecorder()
		if strings.Contains(r.URL.Path, g.other.instance) || strings.Contains(r.URL.RawQuery, g.other.instance) ||
			bytes.Contains(data, []byte(g.other.instance)) {
			g.other.serve(t, response, r)
			if g.other.writes.Load() != 0 {
				signalOther()
			}
			writeWorkerLossFixtureResponse(t, w, response)
			return
		}
		writes, reads := g.primary.writes.Load(), g.primary.reads.Load()
		g.primary.serve(t, response, r)
		switch {
		case g.primary.writes.Load() > writes:
			signalPrimary()
			// Commit the fixture's vendor effect first, then wait for the failing process to
			// exit without writing an HTTP receipt meanwhile.
			select {
			case <-missingResponse:
			case <-r.Context().Done():
			}
			return
		case g.killed.Load() && g.primary.reads.Load() > reads && recoverySeen.CompareAndSwap(false, true):
			g.recoveryReadAt = time.Now().UTC().Truncate(time.Microsecond)
			close(g.recoveryRead)
			select {
			case <-recoveryRead:
			case <-r.Context().Done():
				return
			}
		}
		writeWorkerLossFixtureResponse(t, w, response)
	})
}

func writeWorkerLossFixtureResponse(t *testing.T, w http.ResponseWriter, response *httptest.ResponseRecorder) {
	t.Helper()
	for name, values := range response.Header() {
		w.Header()[name] = values
	}
	w.WriteHeader(response.Code)
	if _, err := w.Write(response.Body.Bytes()); err != nil {
		t.Error("write fixture response: ", err)
	}
}
