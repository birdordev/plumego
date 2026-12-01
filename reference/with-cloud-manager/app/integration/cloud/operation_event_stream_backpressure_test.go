package cloudtest

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"with-cloud-manager/app/routers"
)

func TestAcceptanceOperationEventPageExpiresUnderBackpressure(t *testing.T) {
	db, firstReplica := prepareProjectOperationEventStream(t)
	for offset, status := range []string{"queued", "applying", "observing"} {
		execFreshness(t, db, `INSERT INTO cmp_instance_operation_events (event_id,operation_id,status)
			OVERRIDING SYSTEM VALUE VALUES ($1,'stream-fixture',$2)`, fixtureSequence+int64(offset)+1, status)
	}
	secondReplica, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := secondReplica.Prepare(); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	blocked := make(chan struct{})
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstReplica.ServeHTTP(&eventBackpressureWriter{ResponseWriter: w, request: r.Context(), release: release, blocked: blocked}, r)
	}))
	t.Cleanup(first.Close)
	second := httptest.NewServer(secondReplica)
	t.Cleanup(second.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	open := func(server *httptest.Server, cursor string, status int) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+eventStreamFixturePath, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+freshnessToken)
		req.Header.Set("Last-Event-ID", cursor)
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = response.Body.Close() })
		if response.StatusCode != status {
			t.Fatalf("stream status was %d, want %d", response.StatusCode, status)
		}
		return response
	}
	stream := open(first, "0", http.StatusOK)
	reader := bufio.NewReader(stream.Body)
	cursor, event, _ := readOperationStreamFrame(t, reader)
	if cursor != strconv.FormatInt(fixtureSequence+1, 10) || event != "operation" {
		t.Fatalf("unexpected first frame: cursor=%s event=%s", cursor, event)
	}
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("stream did not enter the backpressure window")
	}
	scheduleResponse(t, secondReplica, http.MethodPut, eventStreamMemberPath, eventStreamAdmin, `"1"`, `{"role":"viewer","active":false}`, http.StatusOK)
	close(release)
	tail, err := io.ReadAll(io.LimitReader(reader, 16<<10))
	if err != nil || len(tail) != 0 {
		t.Fatalf("expired authorization continued writing buffered events: %d bytes, err=%v", len(tail), err)
	}
	open(second, cursor, http.StatusForbidden)
	scheduleResponse(t, secondReplica, http.MethodPut, eventStreamMemberPath, eventStreamAdmin, `"2"`, `{"role":"viewer","active":true}`, http.StatusOK)
	resumed := open(second, cursor, http.StatusOK)
	received, event, _ := readOperationStreamFrame(t, bufio.NewReader(resumed.Body))
	if received != strconv.FormatInt(fixtureSequence+2, 10) || event != "operation" {
		t.Fatalf("authorized resume skipped or replayed events: cursor=%s event=%s", received, event)
	}
}

type eventBackpressureWriter struct {
	http.ResponseWriter
	request   context.Context
	release   <-chan struct{}
	blocked   chan<- struct{}
	deadline  time.Time
	sentEvent bool
	paused    bool
}

func (w *eventBackpressureWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *eventBackpressureWriter) Write(p []byte) (int, error) {
	w.sentEvent = w.sentEvent || bytes.Contains(p, []byte("\nevent: operation\n"))
	return w.ResponseWriter.Write(p)
}

func (w *eventBackpressureWriter) SetWriteDeadline(deadline time.Time) error {
	if err := http.NewResponseController(w.ResponseWriter).SetWriteDeadline(deadline); err != nil {
		return err
	}
	if !deadline.IsZero() {
		w.deadline = deadline
		return nil
	}
	if !w.sentEvent || w.paused {
		return nil
	}
	w.paused = true
	close(w.blocked)
	select {
	case <-w.request.Done():
		return w.request.Err()
	case <-w.release:
	}
	timer := time.NewTimer(time.Until(w.deadline.Add(20 * time.Millisecond)))
	defer timer.Stop()
	select {
	case <-w.request.Done():
		return w.request.Err()
	case <-timer.C:
		return nil
	}
}
