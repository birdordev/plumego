package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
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
