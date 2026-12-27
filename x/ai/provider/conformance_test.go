package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestProviderSubstitution(t *testing.T) {
	for _, kind := range []string{"offline", "http"} {
		t.Run(kind, func(t *testing.T) {
			req := &CompletionRequest{Model: "fixture", Messages: []Message{{Role: RoleUser, Content: "hello"}}, Tools: []Tool{{Function: FunctionDef{Name: "blocked"}}}, ToolChoice: NoneToolChoice()}
			p := streamFixture(t, kind, false)
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := p.CompleteStream(canceled, req); !errors.Is(err, context.Canceled) {
				t.Fatalf("pre-canceled stream: %v", err)
			}
			if _, err := p.Complete(canceled, req); !errors.Is(err, context.Canceled) {
				t.Fatalf("pre-canceled completion: %v", err)
			}
			if stream, err := streamFixture(t, kind, true).CompleteStream(t.Context(), req); err == nil || stream != nil {
				t.Fatalf("initial failure: %v %v", stream, err)
			}
			for _, interrupt := range []bool{false, true} {
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				stream, err := p.CompleteStream(ctx, req)
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				chunk, err := stream.Next()
				if err != nil || chunk.Delta == nil || chunk.Delta.Text != "hello" || chunk.Delta.ToolUse != nil {
					t.Fatalf("chunk: %+v %v", chunk, err)
				}
				want := io.EOF
				if interrupt {
					stop()
					want = context.Canceled
				}
				for range 2 {
					if got, err := stream.Next(); got != nil || !errors.Is(err, want) {
						t.Fatalf("terminal: %v %v, want %v", got, err, want)
					}
				}
			}
		})
	}
}

func streamFixture(t *testing.T, kind string, fail bool) Provider {
	t.Helper()
	if kind == "offline" {
		m := NewMockProvider("fixture")
		if fail {
			m.SetError(errors.New("unavailable"))
		}
		m.SetStreamChunks([]*StreamChunk{{Delta: &ContentDelta{Type: ContentTypeText, Text: "hello"}}})
		return m
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openaiChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Stream || len(req.Tools) != 0 {
			t.Errorf("tool policy or request: %+v %v", req, err)
		}
		if fail {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	return NewOpenAIProvider("fixture", WithOpenAIBaseURL(server.URL), WithOpenAIHTTPClient(server.Client()))
}

func TestIncompleteProviderStream(t *testing.T) {
	for _, kind := range []string{"openai", "claude"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if kind == "claude" {
					_, _ = io.WriteString(w, claudeTextFrame)
					return
				}
				_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"fixture\"}}]}\n\n")
			}))
			defer server.Close()
			var p Provider
			if kind == "claude" {
				p = NewClaudeProvider("fixture", WithClaudeBaseURL(server.URL))
			} else {
				p = NewOpenAIProvider("fixture", WithOpenAIBaseURL(server.URL))
			}
			s, err := p.CompleteStream(t.Context(), &CompletionRequest{Model: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if got, err := s.Next(); err != nil || got == nil || got.Delta == nil || got.Delta.Text != "fixture" {
				t.Fatalf("missing partial result: %v", err)
			}
			if _, err := s.Next(); !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("truncated stream: %v", err)
			}
		})
	}
}
