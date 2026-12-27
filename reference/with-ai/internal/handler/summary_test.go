package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/birdordev/plumego/x/ai/provider"
)

func TestSummaryEmptyDeltas(t *testing.T) {
	text := func(s string) *provider.StreamChunk {
		return &provider.StreamChunk{Delta: &provider.ContentDelta{Type: provider.ContentTypeText, Text: s}}
	}
	tool := text("")
	tool.Delta.ToolUse = &provider.ToolUse{}
	for _, tc := range []struct {
		name          string
		chunks        []*provider.StreamChunk
		code          int
		body, trailer string
	}{
		{"no chunks", nil, 503, "", ""},
		{"empty only", []*provider.StreamChunk{text("")}, 503, "", ""},
		{"empty then text", []*provider.StreamChunk{text(""), text(" "), text("open"), text("")}, 200, " open", "complete"},
		{"empty tool before text", []*provider.StreamChunk{tool, text("open")}, 503, "", ""},
		{"tool after text", []*provider.StreamChunk{text("open"), text(""), tool}, 200, "open", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewSummary(1)
			mock := provider.NewMockProvider("orders")
			mock.SetStreamChunks(tc.chunks)
			h.open = mock.CompleteStream
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
			res := w.Result()
			if w.Code != tc.code || res.Trailer.Get("Summary-Status") != tc.trailer {
				t.Fatalf("status %d, trailer %v", w.Code, res.Trailer)
			}
			if tc.body == "" {
				if w.Flushed || res.Header.Get("Trailer") != "" || !strings.Contains(w.Body.String(), "summary unavailable") {
					t.Fatalf("expected an unflushed error response: %v %q", res.Header, w.Body)
				}
			} else if !w.Flushed || w.Body.String() != tc.body {
				t.Fatalf("stream body %q, flushed %t", w.Body, w.Flushed)
			}
			checkSummaryUsage(t, h, tc.trailer == "complete")
		})
	}
}

func checkSummaryUsage(t *testing.T, h *Summary, success bool) {
	t.Helper()
	var completed int64
	if success {
		completed = 1
	}
	if h.remaining.Load() != 0 || h.completed.Load() != completed || h.failed.Load() != 1-completed {
		t.Fatalf("remaining=%d completed=%d failed=%d", h.remaining.Load(), h.completed.Load(), h.failed.Load())
	}
}

type emptyDeltaTimeout struct{}

func (emptyDeltaTimeout) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	const event = "event: content_block_delta\n" +
		`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":""}}` + "\n\n"
	body := io.MultiReader(strings.NewReader(event), iotest.ErrReader(context.DeadlineExceeded))
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
}

func TestSummaryEmptyDeltaThenTimeout(t *testing.T) {
	h := NewSummary(1)
	client := &http.Client{Transport: emptyDeltaTimeout{}}
	h.open = provider.NewClaudeProvider("", provider.WithClaudeHTTPClient(client)).CompleteStream
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
	if w.Code != http.StatusGatewayTimeout || w.Flushed || w.Result().Header.Get("Trailer") != "" ||
		!strings.Contains(w.Body.String(), "summary unavailable") {
		t.Fatalf("expected timeout before commitment: %d %v %q", w.Code, w.Header(), w.Body)
	}
	checkSummaryUsage(t, h, false)
}

type shortSummaryWriter struct{ *httptest.ResponseRecorder }

func (w shortSummaryWriter) WriteString(s string) (int, error) {
	return w.ResponseRecorder.WriteString(s[:1])
}

func TestSummaryShortWriteCannotComplete(t *testing.T) {
	h := NewSummary(1)
	w := shortSummaryWriter{httptest.NewRecorder()}
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
	if w.Body.String() != "O" || w.Result().Trailer.Get("Summary-Status") != "failed" {
		t.Fatalf("unexpected partial summary: %q, %v", w.Body, w.Header())
	}
	checkSummaryUsage(t, h, false)
}

func TestSummaryBudgetAndTimeout(t *testing.T) {
	h := NewSummary(2)
	call := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/ai/order-summary", nil))
		return w
	}
	if w := call(); !w.Flushed || w.Body.String() != "Order 1: open." {
		t.Fatal(w.Body.String())
	}
	h.open = func(context.Context, *provider.CompletionRequest) (*provider.StreamReader, error) {
		return nil, context.DeadlineExceeded
	}
	if w := call(); w.Code != 504 {
		t.Fatal(w.Code)
	}
	if w := call(); w.Code != 429 {
		t.Fatal(w.Code)
	}
}

func TestSummaryCancellation(t *testing.T) {
	h := NewSummary(1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{})
	done := make(chan struct{})
	h.open = func(ctx context.Context, req *provider.CompletionRequest) (*provider.StreamReader, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/ai/order-summary", nil))
	}()
	<-entered
	cancel()
	<-done
	checkSummaryUsage(t, h, false)
	if _, err := NewAIHandler(discardLogger()).Tools.Execute(t.Context(), "calculator", map[string]any{"expression": "1+1"}); err == nil {
		t.Fatal("calculator must remain denied")
	}
}

func TestTenantBudgets(t *testing.T) {
	for _, tokens := range [][2]string{{"a", "a"}, {"", "b"}} {
		if _, err := TenantSummaries(tokens, 1); err == nil {
			t.Fatal("invalid tokens accepted")
		}
	}
	h, err := TenantSummaries([2]string{"red-test", "blue-test"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/ai/order-summary", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Tenant", "blue")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if call("GET", "unknown").Code != 401 || call("POST", "").Code != 401 {
		t.Fatal("unauthenticated")
	}
	var wg sync.WaitGroup
	codes := make(chan int, 12)
	for range 12 {
		wg.Go(func() { codes <- call("POST", "red-test").Code })
	}
	wg.Wait()
	close(codes)
	n := 0
	for code := range codes {
		if code == 200 {
			n++
		} else if code != 429 {
			t.Fatal(code)
		}
	}
	if n != 2 {
		t.Fatal(n)
	}
	if w := call("GET", "red-test"); !strings.Contains(w.Body.String(), `"completed":2`) {
		t.Fatal(w.Body)
	}
	if w := call("POST", "blue-test"); w.Code != 200 || w.Result().Trailer.Get("Summary-Status") != "complete" {
		t.Fatal(w.Code, w.Header())
	}
}

type disconnect struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w disconnect) Flush() { w.ResponseRecorder.Flush(); w.cancel() }

func TestPartialSummaryAndToolRejection(t *testing.T) {
	h := NewSummary(2)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := disconnect{httptest.NewRecorder(), cancel}
	h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", "/", nil))
	if w.Body.String() != "Order 1: " || w.Result().Trailer.Get("Summary-Status") != "failed" {
		t.Fatal(w.Body, w.Header())
	}
	h.open = func(ctx context.Context, req *provider.CompletionRequest) (*provider.StreamReader, error) {
		mock := provider.NewMockProvider("orders")
		mock.SetStreamChunks([]*provider.StreamChunk{{Delta: &provider.ContentDelta{Type: provider.ContentTypeToolUse, Text: "forbidden"}}})
		return mock.CompleteStream(ctx, req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != 503 || strings.Contains(rec.Body.String(), "forbidden") || h.failed.Load() != 2 {
		t.Fatal(rec.Code, rec.Body)
	}
}
