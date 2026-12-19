package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/x/ai/provider"
)

// Summary 的一个实例对应一个受信任的演示租户，按已接纳的请求计费。
type Summary struct {
	remaining atomic.Int64
	open      func(context.Context, *provider.CompletionRequest) (*provider.StreamReader, error)
}

func NewSummary(limit int64) *Summary {
	h := &Summary{open: offlineSummary}
	h.remaining.Store(limit)
	return h
}

func offlineSummary(ctx context.Context, req *provider.CompletionRequest) (*provider.StreamReader, error) {
	mock := provider.NewMockProvider("orders")
	mock.SetStreamChunks([]*provider.StreamChunk{
		{Delta: &provider.ContentDelta{Type: provider.ContentTypeText, Text: "Order 1: "}},
		{Delta: &provider.ContentDelta{Type: provider.ContentTypeText, Text: "open."}},
	})
	return mock.CompleteStream(ctx, req)
}

func (h *Summary) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return
	}
	for {
		left := h.remaining.Load()
		if left <= 0 {
			_ = contract.WriteError(w, r, contract.NewErrorBuilder().Type(contract.TypeRateLimited).Message("summary budget exhausted").Build())
			return
		}
		if h.remaining.CompareAndSwap(left, left-1) {
			break
		}
	}
	stream, err := h.open(ctx, &provider.CompletionRequest{Model: "mock-model", Messages: []provider.Message{provider.NewTextMessage(provider.RoleUser, "Summarize order 1, status open.")}})
	if err != nil {
		kind := contract.TypeUnavailable
		if errors.Is(err, context.DeadlineExceeded) {
			kind = contract.TypeGatewayTimeout
		}
		_ = contract.WriteError(w, r, contract.NewErrorBuilder().Type(kind).Message("summary unavailable").Build())
		return
	}
	defer stream.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	controller := http.NewResponseController(w)
	for ctx.Err() == nil {
		chunk, err := stream.Next()
		if err == io.EOF {
			return
		}
		if err != nil || chunk == nil || ctx.Err() != nil {
			return
		}
		if chunk.Delta == nil || chunk.Delta.Type != provider.ContentTypeText {
			continue
		}
		if _, err := io.WriteString(w, chunk.Delta.Text); err != nil {
			return
		}
		if err := controller.Flush(); err != nil {
			return
		}
	}
}
