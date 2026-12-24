package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/birdordev/plumego/x/ai/provider"
)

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
