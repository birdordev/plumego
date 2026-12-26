package accesslog

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	contract "github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/middleware"
	internaltelemetry "github.com/birdordev/plumego/middleware/internal/telemetry"
	mwtracing "github.com/birdordev/plumego/middleware/tracing"
	"github.com/birdordev/plumego/router"
)

type logEntry struct {
	msg    string
	fields log.Fields
}

type stubLogger struct {
	baseFields    log.Fields
	entries       *[]logEntry
	mu            *sync.Mutex
	panicOnRecord bool
}

func newStubLogger() *stubLogger {
	entries := make([]logEntry, 0)
	return &stubLogger{baseFields: log.Fields{}, entries: &entries, mu: &sync.Mutex{}}
}

func (l *stubLogger) WithFields(fields log.Fields) log.StructuredLogger {
	merged := make(log.Fields, len(l.baseFields)+len(fields))
	for k, v := range l.baseFields {
		merged[k] = v
	}
	for k, v := range fields {
		merged[k] = v
	}
	return &stubLogger{baseFields: merged, entries: l.entries, mu: l.mu, panicOnRecord: l.panicOnRecord}
}
func (l *stubLogger) With(key string, value any) log.StructuredLogger {
	return l.WithFields(log.Fields{key: value})
}
func (l *stubLogger) Debug(msg string, fields ...log.Fields) { l.record(msg, first(fields)) }
func (l *stubLogger) Info(msg string, fields ...log.Fields)  { l.record(msg, first(fields)) }
func (l *stubLogger) Warn(msg string, fields ...log.Fields)  { l.record(msg, first(fields)) }
func (l *stubLogger) Error(msg string, fields ...log.Fields) { l.record(msg, first(fields)) }
func (l *stubLogger) DebugCtx(ctx context.Context, msg string, fields ...log.Fields) {
	l.record(msg, first(fields))
}
func (l *stubLogger) InfoCtx(ctx context.Context, msg string, fields ...log.Fields) {
	l.record(msg, first(fields))
}
func (l *stubLogger) WarnCtx(ctx context.Context, msg string, fields ...log.Fields) {
	l.record(msg, first(fields))
}
func (l *stubLogger) ErrorCtx(ctx context.Context, msg string, fields ...log.Fields) {
	l.record(msg, first(fields))
}
func (l *stubLogger) Fatal(msg string, fields ...log.Fields) { l.record(msg, first(fields)) }
func (l *stubLogger) FatalCtx(ctx context.Context, msg string, fields ...log.Fields) {
	l.record(msg, first(fields))
}

func first(fields []log.Fields) log.Fields {
	if len(fields) > 0 {
		return fields[0]
	}
	return nil
}

func (l *stubLogger) record(msg string, fields log.Fields) {
	if l.panicOnRecord {
		panic("logger panic")
	}
	merged := make(log.Fields, len(l.baseFields)+len(fields))
	for k, v := range l.baseFields {
		merged[k] = v
	}
	for k, v := range fields {
		merged[k] = v
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.entries = append(*l.entries, logEntry{msg: msg, fields: merged})
}

type spanContextSpan struct {
	traceID string
	spanID  string
	ended   bool
}

func (s *spanContextSpan) End(status, bytes int, traceID string) { s.ended = true }
func (s *spanContextSpan) TraceID() string                       { return s.traceID }
func (s *spanContextSpan) SpanID() string                        { return s.spanID }

type spanContextTracer struct{ span *spanContextSpan }

func (t *spanContextTracer) Start(ctx context.Context, r *http.Request) (context.Context, mwtracing.TraceSpan) {
	t.span = &spanContextSpan{
		traceID: "1234567890abcdef1234567890abcdef",
		spanID:  "1234567890abcdef",
	}
	return ctx, t.span
}

func mustAccesslog(tb testing.TB, logger log.StructuredLogger) middleware.Middleware {
	tb.Helper()
	mw, err := Middleware(Config{Logger: logger})
	if err != nil {
		tb.Fatalf("Middleware returned error: %v", err)
	}
	return mw
}

func TestMiddlewareAddsStructuredFields(t *testing.T) {
	logger := newStubLogger()

	mw := mustAccesslog(t, logger)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if contract.RequestIDFromContext(r.Context()) == "" {
			t.Fatalf("request id should be present in context")
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("ok"))
	})

	req := httptest.NewRequest(http.MethodPost, "/structured", nil)
	req.Header.Set(contract.RequestIDHeader, "trace-123")
	rc := contract.RequestContext{RoutePattern: "/structured/:id", RouteName: "structured"}
	req = req.WithContext(contract.WithRequestContext(req.Context(), rc))
	rec := httptest.NewRecorder()
	mw(handler).ServeHTTP(rec, req)

	if len(*logger.entries) != 1 {
		t.Fatalf("expected one log entry, got %d", len(*logger.entries))
	}
	entry := (*logger.entries)[0]
	if entry.fields["request_id"] != "trace-123" {
		t.Fatalf("expected request id field")
	}
}

func TestMiddlewareCapturesSpanIDFromTracing(t *testing.T) {
	logger := newStubLogger()
	tracer := &spanContextTracer{}
	handler := mustAccesslog(t, logger)(mwtracing.Middleware(tracer)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	req := httptest.NewRequest(http.MethodGet, "/span-log", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if len(*logger.entries) != 1 {
		t.Fatalf("expected one log entry, got %d", len(*logger.entries))
	}
	if (*logger.entries)[0].fields["span_id"] != "1234567890abcdef" {
		t.Fatalf("expected span id in access log, got %v", (*logger.entries)[0].fields["span_id"])
	}
}

func TestMiddlewareLogsOnPanic(t *testing.T) {
	logger := newStubLogger()
	handler := mustAccesslog(t, logger)(mwtracing.Middleware(&spanContextTracer{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		panic("boom")
	})))

	req := httptest.NewRequest(http.MethodGet, "/panic", nil)
	rec := httptest.NewRecorder()
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		handler.ServeHTTP(rec, req)
	}()

	if !panicked {
		t.Fatal("expected panic to propagate")
	}
	if len(*logger.entries) != 1 {
		t.Fatalf("expected one log entry, got %d", len(*logger.entries))
	}
	if got := (*logger.entries)[0].fields["status"]; got != http.StatusAccepted {
		t.Fatalf("logged status = %v, want %d", got, http.StatusAccepted)
	}
}

func TestMiddlewarePreservesDownstreamPanicWhenLoggerPanics(t *testing.T) {
	logger := newStubLogger()
	logger.panicOnRecord = true
	handler := mustAccesslog(t, logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("downstream panic")
	}))

	req := httptest.NewRequest(http.MethodGet, "/panic", nil)
	rec := httptest.NewRecorder()
	defer func() {
		if rec := recover(); rec != "downstream panic" {
			t.Fatalf("panic = %v, want downstream panic", rec)
		}
	}()
	handler.ServeHTTP(rec, req)
}

func TestMiddlewareRejectsNilLogger(t *testing.T) {
	if _, err := Middleware(Config{}); !errors.Is(err, ErrNilLogger) {
		t.Fatalf("Middleware error = %v, want %v", err, ErrNilLogger)
	}
}

type hijackWriter struct {
	header   http.Header
	hijacked bool
}

func (w *hijackWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *hijackWriter) WriteHeader(_ int)           {}
func (w *hijackWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	return nil, nil, errors.New("hijack")
}

func TestMiddlewarePreservesHijacker(t *testing.T) {
	logger := newStubLogger()
	mw := mustAccesslog(t, logger)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatalf("expected Hijacker support")
		}
		_, _, _ = hj.Hijack()
		w.WriteHeader(http.StatusSwitchingProtocols)
	})

	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	rec := &hijackWriter{}
	mw(handler).ServeHTTP(rec, req)

	if !rec.hijacked {
		t.Fatalf("expected hijack to be forwarded to underlying writer")
	}
}

func TestLoggerPanicLeavesNormalResponsesIntact(t *testing.T) {
	for _, tc := range []struct {
		method   string
		explicit bool
	}{
		{http.MethodGet, true}, {http.MethodGet, false}, {http.MethodHead, false},
	} {
		logger := newStubLogger()
		logger.panicOnRecord = true
		handler := mustAccesslog(t, logger)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Application", "original")
			if tc.explicit {
				w.WriteHeader(http.StatusAccepted)
			}
		}))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tc.method, "/", nil))
		want := http.StatusOK
		if tc.explicit {
			want = http.StatusAccepted
		}
		if rec.Code != want || rec.Header().Get("X-Application") != "original" || rec.Body.Len() != 0 {
			t.Fatalf("method=%s status=%d headers=%v body=%q", tc.method, rec.Code, rec.Header(), rec.Body.String())
		}
	}
}

func TestAccessLogUsesRoutePublicationAndCompletionFields(t *testing.T) {
	for _, published := range []bool{false, true} {
		logger := newStubLogger()
		wrap, err := Middleware(Config{Logger: logger})
		if err != nil {
			t.Fatal(err)
		}
		h := wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if published {
				w.(interface{ SetRouteContext(context.Context) }).SetRouteContext(contract.WithRequestContext(r.Context(), contract.RequestContext{RoutePattern: "/items/:id"}))
			}
			rewrite := *r.URL
			rewrite.Path = "/downstream"
			derived := r.Clone(r.Context())
			derived.URL = &rewrite
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(derived.URL.Path))
		}))
		r := httptest.NewRequest(http.MethodGet, "/items/1", nil)
		r = r.WithContext(contract.WithRequestID(r.Context(), "fixture"))
		h.ServeHTTP(httptest.NewRecorder(), r)
		entries := *logger.entries
		var wantRoute any
		if published {
			wantRoute = "/items/:id"
		}
		if len(entries) != 1 {
			t.Fatalf("entries = %v", entries)
		}
		f := entries[0].fields
		if f["path"] != "/items/1" || f["route"] != wantRoute || f["status"] != http.StatusAccepted || f["bytes"] != len("/downstream") || f["request_id"] != "fixture" {
			t.Fatalf("observed fields=%v", f)
		}
	}
}

type shortFixtureLogWriter struct{ http.ResponseWriter }

func (w shortFixtureLogWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p[:min(2, len(p))])
	if err != nil {
		return n, err
	}
	return n, io.ErrClosedPipe
}

func TestAccessLogRecordsMatchedRouteAfterShortWrite(t *testing.T) {
	logger := newStubLogger()
	wrap, err := Middleware(Config{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	r := router.NewRouter()
	if err := r.AddRoute("GET", "/sample/:id", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(201)
		if n, err := w.Write([]byte("fixture")); n != 2 || !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("write=%d err=%v", n, err)
		}
	}), router.WithRouteName("sample")); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	wrap(r).ServeHTTP(shortFixtureLogWriter{rec}, httptest.NewRequest("GET", "/sample/1", nil))
	entries := *logger.entries
	if len(entries) != 1 {
		t.Fatalf("entries=%v", entries)
	}
	f := entries[0].fields
	if f["status"] != 201 || f["bytes"] != 2 || f["route"] != "/sample/:id" || f["route_name"] != "sample" || rec.Body.String() != "fi" {
		t.Fatalf("fields=%v body=%q", f, rec.Body.String())
	}
}

func TestAccessLogSingleLineFields(t *testing.T) {
	logger := newStubLogger()
	mw, err := MiddlewareWithClientIP(Config{Logger: logger}, func(*http.Request) string { return "peer\nspoof" })
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/one%0D%0Atwo?token=private", nil)
	req.Header.Set("User-Agent", "agent\x1b\u2028\u2029\u0085end")
	mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Span-ID", "span\rspoof")
	})).ServeHTTP(httptest.NewRecorder(), req)
	if len(*logger.entries) != 1 {
		t.Fatal("expected one access log")
	}
	fields := (*logger.entries)[0].fields
	for k, want := range map[string]string{"path": "/one\\r\\ntwo", "user_agent": "agent    end", "client_ip": "peer\\nspoof", "span_id": "span\\rspoof"} {
		if fields[k] != want {
			t.Errorf("%s = %q, want %q", k, fields[k], want)
		}
	}
	if req.URL.Path != "/one\r\ntwo" {
		t.Fatal("logging mutated request path")
	}
}

type discardInfoLogger struct{ *stubLogger }

func (discardInfoLogger) Info(string, ...log.Fields) {}

func BenchmarkAccessLogMetadata(b *testing.B) {
	mw, err := Middleware(Config{Logger: discardInfoLogger{newStubLogger()}})
	if err != nil {
		b.Fatal(err)
	}
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	req := httptest.NewRequest(http.MethodGet, "/v1/products/12345", nil)
	req.Header.Set("User-Agent", "Example/1.0 (Linux; x86_64) client/1.0")
	req = req.WithContext(contract.WithRequestID(req.Context(), "req-123"))
	w := httptest.NewRecorder()
	b.ReportAllocs()
	for b.Loop() {
		h.ServeHTTP(w, req)
	}
}

func TestAccessLogBoundsOnlyLoggedMetadata(t *testing.T) {
	logger := newStubLogger()
	mw, err := Middleware(Config{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	agent := strings.Repeat("x", 8192)
	req := httptest.NewRequest(http.MethodGet, "/v1/a%E2%80%AEb", nil)
	req.Header.Set("User-Agent", agent)
	mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != agent || r.URL.Path != "/v1/a\u202eb" {
			t.Error("request changed before handler")
		}
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(httptest.NewRecorder(), req)
	if len(*logger.entries) != 1 {
		t.Fatal("expected one log entry")
	}
	fields := (*logger.entries)[0].fields
	if fields["user_agent"] != "[oversized]" || fields["path"] != "/v1/a b" || fields["status"] != http.StatusNoContent {
		t.Fatal("unexpected logged metadata")
	}
}

func BenchmarkAccessLogMatched(b *testing.B) {
	mw, err := Middleware(Config{Logger: discardInfoLogger{newStubLogger()}})
	if err != nil {
		b.Fatal(err)
	}
	r := router.NewRouter()
	if err := r.AddRoute("GET", "/v1/products/:id", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), router.WithRouteName("product")); err != nil {
		b.Fatal(err)
	}
	r.Freeze()
	h := mw(r)
	req := httptest.NewRequest("GET", "/v1/products/12345", nil)
	req.Header.Set("User-Agent", "Example/1.0")
	req = req.WithContext(contract.WithRequestID(req.Context(), "req-123"))
	w := httptest.NewRecorder()
	b.ReportAllocs()
	for b.Loop() {
		h.ServeHTTP(w, req)
	}
}

func TestAccessLogFieldsOwnTheirSnapshot(t *testing.T) {
	m := internaltelemetry.RequestMetrics{Method: "GET", Path: "/orders/42", Status: 200, Bytes: 12,
		Route: "/orders/:id", UserAgent: "client", RequestID: "first"}
	first := accessLogFields(m, "orders\r\nread", "peer", "span\nvalue")
	m.RequestID, m.Route = "second", ""
	second := accessLogFields(m, "", "other", "")
	if len(first) != 11 || first["route_name"] != "orders\\r\\nread" || first["span_id"] != "span\\nvalue" ||
		first["request_id"] != "first" || first["client_ip"] != "peer" {
		t.Fatalf("unexpected initial fields: %v", first)
	}
	if len(second) != 8 || second["request_id"] != "second" || second["span_id"] != nil ||
		second["route"] != nil || second["route_name"] != nil {
		t.Fatalf("stale optional fields: %v", second)
	}
}
