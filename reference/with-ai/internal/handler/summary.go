package handler

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/security/authn"
	"github.com/birdordev/plumego/x/ai/provider"
)

// Summary tracks admitted requests for one trusted demo tenant.
type Summary struct {
	limit     int64
	remaining atomic.Int64
	completed atomic.Int64
	failed    atomic.Int64
	open      func(context.Context, *provider.CompletionRequest) (*provider.StreamReader, error)
}

func NewSummary(limit int64) *Summary {
	h := &Summary{limit: limit, open: offlineSummary}
	h.remaining.Store(limit)
	return h
}

// TenantSummaries fixes tenant identities at startup so requests cannot create new budgets.
func TenantSummaries(tokens [2]string, limit int64) (http.Handler, error) {
	if tokens == [2]string{} {
		return NewSummary(limit), nil
	}
	red, blue := sha256.Sum256([]byte(tokens[0])), sha256.Sum256([]byte(tokens[1]))
	if tokens[0] == "" || tokens[1] == "" || subtle.ConstantTimeCompare(red[:], blue[:]) == 1 {
		return nil, errors.New("summary requires two distinct credentials")
	}
	auth := [2]authn.Authenticator{authn.StaticToken(tokens[0]), authn.StaticToken(tokens[1])}
	tenants := [2]*Summary{NewSummary(limit), NewSummary(limit)}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var tenant *Summary
		for i, a := range auth {
			if _, err := a.Authenticate(r); err == nil {
				tenant = tenants[i]
			}
		}
		if tenant == nil {
			_ = contract.WriteError(w, r, contract.NewErrorBuilder().Type(contract.TypeUnauthorized).Message("authentication required").Build())
			return
		}
		tenant.ServeHTTP(w, r)
	}), nil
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
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		completed, failed := h.completed.Load(), h.failed.Load()
		left := h.remaining.Load()
		_ = contract.WriteResponse(w, r, http.StatusOK, map[string]int64{"admitted": h.limit - left, "remaining": left, "completed": completed, "failed": failed}, nil)
		return
	}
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
	success := false
	defer func() {
		if success {
			h.completed.Add(1)
		} else {
			h.failed.Add(1)
		}
	}()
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
	w.Header().Set("Trailer", "Summary-Status")
	wrote := false
	defer func() {
		if wrote && !success {
			w.Header().Set("Summary-Status", "failed")
		}
	}()
	controller := http.NewResponseController(w)
	for {
		var chunk *provider.StreamChunk
		err := ctx.Err()
		if err == nil {
			chunk, err = stream.Next()
		}
		if err == io.EOF && wrote && ctx.Err() == nil {
			success = true
			w.Header().Set("Summary-Status", "complete")
			return
		}
		if err != nil || chunk == nil || ctx.Err() != nil || (chunk.Delta != nil && (chunk.Delta.ToolUse != nil || chunk.Delta.Type == provider.ContentTypeToolUse)) {
			if !wrote {
				w.Header().Del("Trailer")
				w.Header().Del("Content-Type")
				kind := contract.TypeUnavailable
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
					kind = contract.TypeGatewayTimeout
				}
				_ = contract.WriteError(w, r, contract.NewErrorBuilder().Type(kind).Message("summary unavailable").Build())
			}
			return
		}
		if chunk.Delta == nil || chunk.Delta.Type != provider.ContentTypeText || chunk.Delta.Text == "" {
			continue
		}
		wrote = true
		if n, err := io.WriteString(w, chunk.Delta.Text); err != nil || n != len(chunk.Delta.Text) {
			return
		}
		if err := controller.Flush(); err != nil {
			return
		}
	}
}
