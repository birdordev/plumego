package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

const watchFixtureToken = "fixture-operation-watch-token"

func TestAcceptanceOperationWatchRecoversFromDisconnectAndUnavailable(t *testing.T) {
	const after = int64(9007199254740993)
	fingerprint := strings.Repeat("a", 64)
	var count atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/prefix/v1/tenants/tenant/projects/project/operations/op/events/stream" ||
			r.Header.Get("Authorization") != "Bearer "+watchFixtureToken || r.Header.Get("Accept") != "text/event-stream" ||
			r.URL.Query().Get("after") != strconv.FormatInt(after, 10) {
			t.Error("watch did not use the scoped event stream")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		attempt := count.Add(1)
		cursor, anchor := "", ""
		if attempt > 1 {
			cursor = strconv.FormatInt(after+1, 10)
			anchor = fingerprint
		}
		if r.Header.Get("Last-Event-ID") != cursor || r.Header.Get("Operation-Event-Cursor-Fingerprint") != anchor {
			t.Errorf("attempt %d used a different resume cursor", attempt)
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		switch attempt {
		case 1:
			writeWatchFixture(t, w, "retry: 2000\r\n: connected\r\n\r\n"+watchFixtureFrame(after+1, "applying", fingerprint)+
				strings.TrimSuffix(watchFixtureFrame(after+2, "observing", strings.Repeat("b", 64)), "\n"))
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 3:
			w.Header().Set("Operation-Event-Cursor-Verified", "true")
			writeWatchFixture(t, w, watchFixtureFrame(after+1, "applying", fingerprint)+watchFixtureFrame(after+2, "observing", strings.Repeat("b", 64))+
				watchFixtureFrame(after+3, "succeeded", strings.Repeat("c", 64)))
		default:
			t.Error("watch reconnected after a terminal event")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	var output bytes.Buffer
	token := watchFixtureToken
	args := []string{"watch", "tenant", "project", "op", "--after", strconv.FormatInt(after, 10), "--timeout", "12s"}
	if err := RunOperationsClient(t.Context(), args, server.URL+"/prefix", token, nil, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n")
	if len(lines) != 3 || count.Load() != 3 {
		t.Fatalf("unexpected watch count: lines=%d connections=%d", len(lines), count.Load())
	}
	for i, status := range []string{"applying", "observing", "succeeded"} {
		var event operations.OperationEvent
		if err := json.Unmarshal([]byte(lines[i]), &event); err != nil || event.Sequence != after+int64(i)+1 || event.Status != status ||
			!operations.ValidEventCursorFingerprint(event.CursorFingerprint) {
			t.Fatalf("wrong event at index %d: %+v, %v", i, event, err)
		}
	}
}

func TestOperationWatchStopsOnDeniedOrInvalidStream(t *testing.T) {
	for _, test := range []struct {
		name, media, body, want string
		status                  int
		written                 bool
	}{
		{name: "unauthorized", status: 401, body: watchFixtureToken, want: "HTTP 401"},
		{name: "forbidden", status: 403, body: watchFixtureToken, want: "HTTP 403"},
		{name: "redirect", status: 307, body: watchFixtureToken, want: "HTTP 307"},
		{name: "revoked", media: "text/event-stream", body: "event: access-revoked\ndata: {}\n\n", want: "access was revoked"},
		{name: "wrong-media", media: "application/json", body: watchFixtureToken, want: "invalid operation event stream"},
		{name: "wrong-id", media: "text/event-stream", body: strings.Replace(watchFixtureFrame(7, "queued"), "id: 7", "id: 8", 1), want: "invalid operation event stream"},
		{name: "too-long", media: "text/event-stream", body: "data: " + strings.Repeat("x", 8192) + "\n\n", want: "invalid operation event stream"},
		{name: "failed", media: "text/event-stream", body: watchFixtureFrame(7, "failed"), want: "operation reached failed state", written: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if test.status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", "/redirect-target")
				}
				w.Header().Set("Content-Type", test.media)
				if test.status != 0 {
					w.WriteHeader(test.status)
				}
				writeWatchFixture(t, w, test.body)
			}))
			defer server.Close()
			var output bytes.Buffer
			args := []string{"watch", "tenant", "project", "op", "--timeout", "1s"}
			err := RunOperationsClient(t.Context(), args, server.URL, watchFixtureToken, nil, &output, server.Client().Transport)
			if err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), watchFixtureToken) ||
				(output.Len() != 0) != test.written || calls.Load() != 1 {
				t.Fatalf("unexpected watch result, connections=%d output bytes=%d error=%v", calls.Load(), output.Len(), err)
			}
		})
	}
}

func TestOperationWatchReturnsPreviouslyConsumedTerminalResult(t *testing.T) {
	for _, status := range []string{"succeeded", "failed", "queued", ""} {
		t.Run(status, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Query().Get("after") != "9007199254740993" || r.Header.Get("Prefer") != "operation-terminal-status" {
					t.Error("watch did not send the consumed terminal cursor")
				}
				w.Header().Set("Operation-Status", status)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			var output bytes.Buffer
			args := []string{"watch", "tenant", "project", "op", "--after", "9007199254740993", "--timeout", "1s"}
			err := RunOperationsClient(t.Context(), args, server.URL, watchFixtureToken, nil, &output, server.Client().Transport)
			want := map[string]error{"succeeded": nil, "failed": errWatchedOperationFailed, "queued": errInvalidWatchStream, "": errInvalidWatchStream}[status]
			if err != want || output.Len() != 0 || calls.Load() != 1 {
				t.Fatalf("terminal watch made %d requests, wrote %d bytes and returned %v, want %v", calls.Load(), output.Len(), err, want)
			}
		})
	}
}

func TestOperationWatchReportsCursorAheadOfRestoredHistory(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Operation-Event-Last-Sequence", "9007199254740992")
		w.WriteHeader(http.StatusConflict)
	}))
	defer server.Close()
	var output bytes.Buffer
	args := []string{"watch", "tenant", "project", "op", "--after", "9007199254740993", "--timeout", "1s"}
	err := RunOperationsClient(t.Context(), args, server.URL, watchFixtureToken, nil, &output, server.Client().Transport)
	if err == nil || !strings.Contains(err.Error(), "9007199254740992") || output.Len() != 0 || calls.Load() != 1 {
		t.Fatalf("watch made %d requests, wrote %d bytes and returned %v", calls.Load(), output.Len(), err)
	}
}

func TestOperationWatchRequiresVerificationOfSavedEvent(t *testing.T) {
	const saved = "9007199254740993"
	fingerprint := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, want string
		status     int
	}{
		{"diverged", "does not match available history", http.StatusConflict},
		{"old-api-stream", "verification was not confirmed", http.StatusOK},
		{"old-api-terminal", "verification was not confirmed", http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("after") != saved || r.Header.Get("Operation-Event-Cursor-Fingerprint") != fingerprint {
					t.Error("saved cursor and fingerprint were not sent together")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Operation-Status", "succeeded")
				if tc.status == http.StatusConflict {
					w.Header().Set("Operation-Event-Last-Sequence", "9007199254740994")
					w.Header().Set("Operation-Event-Cursor-Conflict", "diverged")
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			var output bytes.Buffer
			args := []string{"watch", "tenant", "project", "op", "--after", saved, "--after-fingerprint", fingerprint, "--timeout", "1s"}
			err := RunOperationsClient(t.Context(), args, server.URL, watchFixtureToken, nil, &output, server.Client().Transport)
			if err == nil || !strings.Contains(err.Error(), tc.want) || output.Len() != 0 {
				t.Fatalf("saved event verification returned %v after writing %d bytes", err, output.Len())
			}
		})
	}
}

func TestOperationWatchStopsOnCancellationAndShortWrite(t *testing.T) {
	started, ended := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(r.URL.Path, "/active/") {
			writeWatchFixture(t, w, ": connected\n\n")
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Error(err)
			}
			close(started)
			<-r.Context().Done()
			close(ended)
			return
		}
		writeWatchFixture(t, w, watchFixtureFrame(1, "queued")+watchFixtureFrame(2, "succeeded"))
	}))
	defer server.Close()
	args := []string{"watch", "tenant", "project", "op", "--timeout", "1s"}
	err := RunOperationsClient(t.Context(), args, server.URL, watchFixtureToken, nil, watchShortWriter{}, server.Client().Transport)
	if err == nil || !strings.Contains(err.Error(), "short write") {
		t.Fatalf("short write was not surfaced: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = RunOperationsClient(ctx, args, server.URL, watchFixtureToken, nil, io.Discard, server.Client().Transport)
	if err != context.Canceled {
		t.Fatalf("canceled watch returned %v", err)
	}

	active, stop := context.WithCancel(t.Context())
	defer stop()
	result := make(chan error, 1)
	go func() {
		result <- RunOperationsClient(active, []string{"watch", "tenant", "project", "active", "--timeout", "5s"},
			server.URL, watchFixtureToken, nil, io.Discard, server.Client().Transport)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("watch failed to open the active connection")
	}
	stop()
	select {
	case err := <-result:
		if err != context.Canceled {
			t.Fatalf("closing an active watch returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watch did not exit after cancellation")
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("watch cancellation did not release the server connection")
	}
}

type watchShortWriter struct{}

func (watchShortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func watchFixtureFrame(sequence int64, status string, fingerprints ...string) string {
	event := operations.OperationEvent{Sequence: sequence, Status: status, RecordedAt: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)}
	if len(fingerprints) != 0 {
		event.CursorFingerprint = fingerprints[0]
	}
	data, _ := json.Marshal(event)
	return fmt.Sprintf("id: %d\nevent: operation\ndata: %s\n\n", sequence, data)
}

func writeWatchFixture(t *testing.T, w io.Writer, data string) {
	t.Helper()
	if _, err := io.WriteString(w, data); err != nil {
		t.Error(err)
	}
}
