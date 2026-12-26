package conformance_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/middleware"
	"github.com/birdordev/plumego/middleware/accesslog"
	"github.com/birdordev/plumego/middleware/bodylimit"
	"github.com/birdordev/plumego/middleware/compression"
	"github.com/birdordev/plumego/middleware/cors"
	"github.com/birdordev/plumego/middleware/debug"
	"github.com/birdordev/plumego/middleware/httpmetrics"
	"github.com/birdordev/plumego/middleware/recovery"
	"github.com/birdordev/plumego/middleware/requestid"
	"github.com/birdordev/plumego/middleware/singleflight"
	"github.com/birdordev/plumego/middleware/timeout"
	"github.com/birdordev/plumego/middleware/tracing"
	"github.com/birdordev/plumego/router"
)

func TestResponseWriterConformanceInvalidStatusRecovery(t *testing.T) {
	for _, tc := range []struct {
		name string
		wrap middleware.Middleware
		vary string
	}{
		{"bodylimit", bodylimit.Middleware(bodylimit.Config{MaxBytes: 1024}), ""},
		{"gzip", compression.Middleware(compression.DefaultConfig()), "Accept-Encoding"},
		{"cors", cors.Middleware(cors.CORSOptions{}), "Origin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := tc.wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				var recovered any
				func() {
					defer func() { recovered = recover() }()
					w.WriteHeader(1000)
				}()
				if recovered == nil {
					t.Error("invalid status did not panic at WriteHeader")
				}
				if got := w.Header().Get("Vary"); got != "" {
					t.Errorf("invalid status set Vary to %q", got)
				}
				w.Header().Del("Vary")
				w.WriteHeader(http.StatusAccepted)
				w.WriteHeader(1000) // A repeated final status is ignored.
				if _, err := io.WriteString(w, "accepted"); err != nil {
					t.Errorf("write after recovery: %v", err)
				}
			}))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept-Encoding", "gzip")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if got := w.Result().Header.Get("Vary"); w.Code != http.StatusAccepted || got != tc.vary {
				t.Errorf("status=%d Vary=%q, want 202 and %q", w.Code, got, tc.vary)
			}
			var body io.Reader = w.Body
			if tc.name == "gzip" {
				r, err := gzip.NewReader(body)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = r.Close() }()
				body = r
			}
			if got, err := io.ReadAll(body); err != nil || string(got) != "accepted" {
				t.Errorf("body=%q error=%v, want accepted", got, err)
			}
		})
	}
}

func TestResponseWriterConformancePanicPropagation(t *testing.T) {
	tests := []struct {
		name string
		mw   middleware.Middleware
	}{
		{name: "bodylimit", mw: bodylimit.Middleware(bodylimit.Config{MaxBytes: 1024})},
		{name: "coalesce", mw: singleflight.New(singleflight.Config{Timeout: time.Second}).Middleware()},
		{name: "compression", mw: compression.Middleware(compression.Config{})},
		{name: "timeout", mw: timeout.Middleware(timeout.Config{Timeout: time.Second})},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			handler := tc.mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				panic("conformance panic")
			}))
			req := httptest.NewRequest(http.MethodGet, "/panic", nil)
			req.Header.Set("Accept-Encoding", "gzip")

			defer func() {
				if rec := recover(); rec != "conformance panic" {
					t.Fatalf("panic = %v, want conformance panic", rec)
				}
			}()
			handler.ServeHTTP(httptest.NewRecorder(), req)
		})
	}
}

func TestResponseWriterConformanceFlushForwarding(t *testing.T) {
	tests := []struct {
		name string
		mw   middleware.Middleware
	}{
		{name: "bodylimit", mw: bodylimit.Middleware(bodylimit.Config{MaxBytes: 1024})},
		{name: "coalesce", mw: singleflight.New(singleflight.Config{Timeout: time.Second}).Middleware()},
		{name: "compression", mw: compression.Middleware(compression.Config{})},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			writer := &conformanceFlushWriter{ResponseRecorder: httptest.NewRecorder()}
			handler := tc.mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				flusher, ok := w.(http.Flusher)
				if !ok {
					t.Fatalf("%s wrapper does not expose http.Flusher", tc.name)
				}
				flusher.Flush()
			}))
			req := httptest.NewRequest(http.MethodGet, "/flush", nil)
			req.Header.Set("Accept-Encoding", "gzip")

			handler.ServeHTTP(writer, req)

			if writer.flushed == 0 {
				t.Fatalf("%s wrapper did not forward Flush", tc.name)
			}
		})
	}
}

func TestResponseWriterConformanceGzipHijackBeforeCompression(t *testing.T) {
	writer := &conformanceHijackWriter{}
	handler := compression.Middleware(compression.Config{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("gzip wrapper does not expose http.Hijacker before compression")
		}
		if _, _, err := hijacker.Hijack(); err != nil {
			t.Fatalf("Hijack returned error: %v", err)
		}
	}))
	req := httptest.NewRequest(http.MethodGet, "/hijack", nil)
	req.Header.Set("Accept-Encoding", "gzip")

	handler.ServeHTTP(writer, req)

	if !writer.hijacked {
		t.Fatal("underlying writer was not hijacked")
	}
}

func TestResponseWriterConformancePostTimeoutWriteReturnsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		type writeResult struct {
			n   int
			err error
		}
		result := make(chan writeResult, 1)

		handler := timeout.Middleware(timeout.Config{Timeout: 10 * time.Millisecond})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-release
			n, err := w.Write([]byte("late"))
			result <- writeResult{n: n, err: err}
		}))

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/timeout", nil))
		close(release)

		if rec.Code != http.StatusGatewayTimeout {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusGatewayTimeout)
		}
		select {
		case got := <-result:
			if got.n != 0 {
				t.Fatalf("post-timeout write bytes = %d, want 0", got.n)
			}
			if !errors.Is(got.err, context.DeadlineExceeded) {
				t.Fatalf("post-timeout write error = %v, want context deadline exceeded", got.err)
			}
		case <-time.After(time.Second):
			t.Fatal("handler did not attempt post-timeout write")
		}
	})
}

func TestResponseWriterConformanceGzipPartialPanicFinalizesStream(t *testing.T) {
	handler := compression.Middleware(compression.Config{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("partial"))
		panic("boom")
	}))
	req := httptest.NewRequest(http.MethodGet, "/partial", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic")
			}
		}()
		handler.ServeHTTP(rec, req)
	}()

	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", rec.Header().Get("Content-Encoding"))
	}
	if got := conformanceGunzip(t, rec.Body.Bytes()); got != "partial" {
		t.Fatalf("decompressed body = %q, want partial", got)
	}
}

func TestResponseWriterConformanceGzipFlushBeforeWritePassesThrough(t *testing.T) {
	handler := compression.Middleware(compression.Config{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("gzip wrapper does not expose http.Flusher")
		}
		flusher.Flush()
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("after flush"))
	}))
	req := httptest.NewRequest(http.MethodGet, "/flush-write", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if !rec.Flushed {
		t.Fatal("underlying recorder was not flushed")
	}
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("Content-Encoding = %q, want empty", rec.Header().Get("Content-Encoding"))
	}
	if rec.Body.String() != "after flush" {
		t.Fatalf("body = %q, want after flush", rec.Body.String())
	}
}

func TestResponseWriterConformanceOptionalInterfaceMatrix(t *testing.T) {
	tests := []struct {
		name      string
		mw        middleware.Middleware
		hasUnwrap bool
		hasFlush  bool
		hasHijack bool
		needsGzip bool
	}{
		{
			name:      "accesslog",
			mw:        newConformanceAccessLog(t),
			hasUnwrap: true,
			hasFlush:  true,
			hasHijack: true,
		},
		{name: "bodylimit", mw: bodylimit.Middleware(bodylimit.Config{MaxBytes: 1024}), hasUnwrap: true, hasFlush: true, hasHijack: true},
		{name: "coalesce", mw: singleflight.New(singleflight.Config{Timeout: time.Second}).Middleware(), hasUnwrap: true, hasFlush: true, hasHijack: true},
		{name: "compression", mw: compression.Middleware(compression.Config{}), hasUnwrap: true, hasFlush: true, hasHijack: true, needsGzip: true},
		{name: "debug", mw: debug.Middleware(debug.DefaultConfig()), hasUnwrap: true, hasFlush: true, hasHijack: true},
		{name: "httpmetrics", mw: httpmetrics.Middleware(conformanceObserver{}), hasUnwrap: true, hasFlush: true, hasHijack: true},
		{name: "recovery", mw: newConformanceRecovery(t), hasUnwrap: true, hasFlush: true, hasHijack: true},
		{name: "timeout", mw: timeout.Middleware(timeout.Config{Timeout: time.Second})},
		{name: "tracing", mw: tracing.Middleware(&conformanceTracer{}), hasUnwrap: true, hasFlush: true, hasHijack: true},
	}

	for _, tc := range tests {
		t.Run(tc.name+"/unwrap", func(t *testing.T) {
			result := make(chan bool, 1)
			handler := tc.mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, ok := w.(interface{ Unwrap() http.ResponseWriter })
				result <- ok
			}))
			handler.ServeHTTP(httptest.NewRecorder(), conformanceRequest(tc.needsGzip))
			if got := <-result; got != tc.hasUnwrap {
				t.Fatalf("Unwrap exposure = %v, want %v", got, tc.hasUnwrap)
			}
		})

		t.Run(tc.name+"/flush", func(t *testing.T) {
			result := make(chan bool, 1)
			writer := &conformanceFlushWriter{ResponseRecorder: httptest.NewRecorder()}
			handler := tc.mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				flusher, ok := w.(http.Flusher)
				if ok {
					flusher.Flush()
				}
				result <- ok
			}))
			handler.ServeHTTP(writer, conformanceRequest(tc.needsGzip))
			if got := <-result; got != tc.hasFlush {
				t.Fatalf("Flush exposure = %v, want %v", got, tc.hasFlush)
			}
			if tc.hasFlush && writer.flushed == 0 {
				t.Fatal("Flush was exposed but did not reach the underlying writer")
			}
		})

		for _, path := range []string{"direct", "unwrap"} {
			t.Run(tc.name+"/hijack/"+path, func(t *testing.T) {
				writer := &conformanceHijackWriter{}
				var dst http.ResponseWriter = writer
				if path == "unwrap" {
					dst = conformanceUnwrapWriter{dst}
				}
				handler := tc.mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if _, exposed := w.(http.Hijacker); exposed != tc.hasHijack {
						t.Errorf("Hijack exposure = %v, want %v", exposed, tc.hasHijack)
					}
					_, rw, err := http.NewResponseController(w).Hijack()
					if tc.hasHijack {
						if err != nil || rw == nil {
							t.Errorf("Hijack returned writer %v, error %v", rw, err)
						}
					} else if !errors.Is(err, http.ErrNotSupported) {
						t.Errorf("Hijack error = %v, want ErrNotSupported", err)
					}
				}))
				handler.ServeHTTP(dst, conformanceRequest(tc.needsGzip))
				if writer.hijacked != tc.hasHijack {
					t.Fatalf("underlying Hijack called = %v, want %v", writer.hijacked, tc.hasHijack)
				}
			})
		}
	}
}

type conformanceUnwrapWriter struct{ http.ResponseWriter }

func (w conformanceUnwrapWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type conformanceFlushWriter struct {
	*httptest.ResponseRecorder
	flushed int
}

func (w *conformanceFlushWriter) Flush() {
	w.flushed++
	w.ResponseRecorder.Flush()
}

type conformanceHijackWriter struct {
	header   http.Header
	hijacked bool
}

func (w *conformanceHijackWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *conformanceHijackWriter) WriteHeader(int) {}

func (w *conformanceHijackWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

func (w *conformanceHijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	var rw bytes.Buffer
	return nil, bufio.NewReadWriter(bufio.NewReader(&rw), bufio.NewWriter(&rw)), nil
}

func conformanceGunzip(t *testing.T, body []byte) string {
	t.Helper()

	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("open gzip reader: %v", err)
	}
	defer reader.Close()

	decoded, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read gzip body: %v", err)
	}
	return string(decoded)
}

func conformanceRequest(needsGzip bool) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/matrix", nil)
	if needsGzip {
		req.Header.Set("Accept-Encoding", "gzip")
	}
	return req
}

type conformanceObserver struct{}

func (conformanceObserver) ObserveHTTP(context.Context, string, string, int, int, time.Duration) {}

type conformanceTracer struct{}

func (*conformanceTracer) Start(ctx context.Context, r *http.Request) (context.Context, tracing.TraceSpan) {
	return ctx, conformanceSpan{}
}

type conformanceSpan struct{}

func (conformanceSpan) End(int, int, string) {}
func (conformanceSpan) TraceID() string      { return "" }
func (conformanceSpan) SpanID() string       { return "" }

type observingFunc func(path string, status, bytes int)

func (fn observingFunc) ObserveHTTP(_ context.Context, _ string, path string, status, bytes int, _ time.Duration) {
	fn(path, status, bytes)
}

func TestLayeredObserversSeeSameCommittedRoute(t *testing.T) {
	r := router.NewRouter()
	const route = "/items/:id"
	if err := r.AddRoute(http.MethodGet, route, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "ok")
	})); err != nil {
		t.Fatal(err)
	}

	type observation struct {
		path          string
		status, bytes int
	}
	var outer, inner []observation
	buildObserver := func(samples *[]observation) middleware.Middleware {
		return httpmetrics.Middleware(observingFunc(func(path string, status, bytes int) {
			*samples = append(*samples, observation{path, status, bytes})
		}))
	}
	wrapped := middleware.NewChain(buildObserver(&outer), buildObserver(&inner), timeout.Middleware(timeout.Config{Timeout: time.Second})).Build(r)
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/items/42", nil))
	want := observation{route, http.StatusCreated, 2}
	if len(outer) != 1 || len(inner) != 1 || outer[0] != want || inner[0] != want ||
		rec.Code != want.status || rec.Body.String() != "ok" {
		t.Fatalf("outer=%+v inner=%+v status=%d body=%q", outer, inner, rec.Code, rec.Body.String())
	}
}

type unsupportedVaryFlushDestination struct{ http.ResponseWriter }

func (unsupportedVaryFlushDestination) FlushError() error { return http.ErrNotSupported }

func TestVaryFallbackAfterUnsupportedFlush(t *testing.T) {
	h := compression.Middleware(compression.DefaultConfig())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := http.NewResponseController(w).Flush(); !errors.Is(err, http.ErrNotSupported) {
			t.Errorf("Flush() = %v", err)
		}
		w.Header().Set("Vary", "Origin")
		w.WriteHeader(http.StatusAccepted)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(unsupportedVaryFlushDestination{rec}, httptest.NewRequest(http.MethodGet, "/", nil))
	got := strings.Join(rec.Result().Header.Values("Vary"), ", ")
	if rec.Code != http.StatusAccepted || got != "Origin, Accept-Encoding, Accept" {
		t.Fatalf("status=%d Vary=%q", rec.Code, got)
	}
}

type recoveryFlushDestination struct {
	*httptest.ResponseRecorder
	flushErr     error
	finalHeaders int
}

func (w *recoveryFlushDestination) WriteHeader(status int) {
	w.finalHeaders++
	w.ResponseRecorder.WriteHeader(status)
}

func (w *recoveryFlushDestination) FlushError() error {
	if !errors.Is(w.flushErr, http.ErrNotSupported) {
		w.WriteHeader(http.StatusAccepted)
	}
	return w.flushErr
}

func TestRecoveryAfterFlushFailureRespectsCommitOwnership(t *testing.T) {
	mw, err := recovery.Middleware(recovery.Config{Logger: log.NewLogger(log.LoggerConfig{Format: log.LoggerFormatDiscard})})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		flushErr error
		want     int
	}{
		{http.ErrNotSupported, http.StatusInternalServerError},
		{io.ErrClosedPipe, http.StatusAccepted},
	} {
		w := &recoveryFlushDestination{ResponseRecorder: httptest.NewRecorder(), flushErr: tc.flushErr}
		handler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if err := http.NewResponseController(w).Flush(); !errors.Is(err, tc.flushErr) {
				t.Errorf("Flush = %v, want %v", err, tc.flushErr)
			}
			panic("fixture")
		}))
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.finalHeaders != 1 || w.Code != tc.want || (tc.want == http.StatusAccepted && w.Body.Len() != 0) {
			t.Fatalf("flush=%v commits=%d status=%d body=%q", tc.flushErr, w.finalHeaders, w.Code, w.Body)
		}
	}
}

func TestObservedFinalStatusAfterEarlyHintsAndRecovery(t *testing.T) {
	wrap, err := recovery.Middleware(recovery.Config{Logger: log.NewLogger(log.LoggerConfig{Format: log.LoggerFormatDiscard})})
	if err != nil {
		t.Fatal(err)
	}
	for _, abort := range []bool{false, true} {
		var observed []int
		observer := observingFunc(func(_ string, status, _ int) { observed = append(observed, status) })
		h := httpmetrics.Middleware(observer)(wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			if abort {
				panic("fixture")
			}
			w.WriteHeader(http.StatusNoContent)
		})))
		dst := &recoveryFlushDestination{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(dst, httptest.NewRequest("GET", "/fixture", nil))
		want := http.StatusNoContent
		if abort {
			want = http.StatusInternalServerError
		}
		if len(observed) != 1 || observed[0] != want {
			t.Fatalf("abort=%t observed=%v", abort, observed)
		}
	}
}

type idCaptureObserver struct{ ids []string }

func (o *idCaptureObserver) ObserveHTTP(ctx context.Context, _, _ string, _, _ int, _ time.Duration) {
	o.ids = append(o.ids, contract.RequestIDFromContext(ctx))
}

func TestLayeredObserversShareSelectedRequestIDAcrossOrder(t *testing.T) {
	for _, outer := range []bool{false, true} {
		for _, header := range []string{"", "existing"} {
			var output bytes.Buffer
			seen := ""
			calls := 0
			id := requestid.Middleware(requestid.WithGenerator(func() string { calls++; return "explicit" }))
			observer := new(idCaptureObserver)
			access, err := accesslog.Middleware(accesslog.Config{Logger: log.NewLogger(log.LoggerConfig{Format: log.LoggerFormatJSON, Output: &output})})
			if err != nil {
				t.Fatal(err)
			}
			var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = contract.RequestIDFromContext(r.Context())
				w.WriteHeader(204)
			})
			if !outer {
				handler = id(handler)
			}
			handler = access(httpmetrics.Middleware(observer)(handler))
			if outer {
				handler = id(handler)
			}
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set(contract.RequestIDHeader, header)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			wantCalls := 0
			if outer && header == "" {
				wantCalls = 1
			}
			if seen == "" || w.Header().Get(contract.RequestIDHeader) != seen || len(observer.ids) != 1 ||
				observer.ids[0] != seen || !strings.Contains(output.String(), `"request_id":"`+seen+`"`) || calls != wantCalls ||
				(header != "" && seen != header) || (wantCalls == 1 && seen != "explicit") {
				t.Fatalf("outer=%t header=%q got=%q observed=%v calls=%d output=%q", outer, header, seen, observer.ids, calls, output.String())
			}
		}
	}
}
