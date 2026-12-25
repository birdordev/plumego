package requestid

import (
	"context"
	"net/http"

	"github.com/birdordev/plumego/contract"
)

// net/http canonicalizes "ID" as "Id". Use its spelling to avoid allocating
// a canonical key on every header read and write.
const canonicalHeader = "X-Request-Id"

// RequestIDFromRequest extracts the canonical request id from context or headers.
func RequestIDFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if id := contract.RequestIDFromContext(r.Context()); id != "" {
		return id
	}
	return acceptedRequestID(r.Header.Get(canonicalHeader))
}

// AttachRequestID stores an accepted request id in context and headers.
// If requested, it writes the header on a copy of the incoming header map.
func AttachRequestID(w http.ResponseWriter, r *http.Request, id string, includeInRequest bool) *http.Request {
	if r == nil {
		return r
	}
	id = acceptedRequestID(id)
	if id == "" {
		return r
	}
	return attachAcceptedID(w, r, contract.WithRequestID(r.Context(), id), id, includeInRequest)
}

// attachAcceptedID receives a canonical ID and its validated context.
func attachAcceptedID(w http.ResponseWriter, r *http.Request, ctx context.Context, id string, includeInRequest bool) *http.Request {
	if r == nil {
		return nil
	}
	r = r.WithContext(ctx)
	if includeInRequest {
		r.Header = r.Header.Clone()
		if r.Header == nil {
			r.Header = make(http.Header)
		}
		r.Header.Set(canonicalHeader, id)
	}
	if w != nil {
		w.Header().Set(canonicalHeader, id)
	}
	return r
}

// EnsureRequestID returns an existing request id or generates one when missing.
func EnsureRequestID(r *http.Request, generate func() string) string {
	_, id := ensureRequestContext(r, generate)
	return id
}

// Preserve the caller context and reuse the context built during validation.
// Rejected replacements cannot inherit an ID here: existing IDs win first.
func ensureRequestContext(r *http.Request, generate func() string) (context.Context, string) {
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
		if id := contract.RequestIDFromContext(ctx); id != "" {
			return ctx, id
		}
		if raw := r.Header.Get(canonicalHeader); raw != "" {
			selected := contract.WithRequestID(ctx, raw)
			if id := contract.RequestIDFromContext(selected); id != "" {
				return selected, id
			}
		}
	}
	if generate != nil {
		selected := contract.WithRequestID(ctx, generate())
		if id := contract.RequestIDFromContext(selected); id != "" {
			return selected, id
		}
	}
	id := NewRequestID()
	return contract.WithRequestID(ctx, id), id
}

func acceptedRequestID(id string) string {
	// Use an empty context so rejection cannot fall back to a previously attached ID.
	return contract.RequestIDFromContext(contract.WithRequestID(context.Background(), id))
}
