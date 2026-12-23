package concurrencylimit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
)

func TestStreamCancellationReleasesCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		handler := Middleware(DefaultConfig(1))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/stream" {
				w.Header().Set("Content-Type", "text/event-stream")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stream := httptest.NewRecorder()
		go handler.ServeHTTP(stream, httptest.NewRequestWithContext(ctx, "GET", "/stream", nil))
		synctest.Wait()
		if !stream.Flushed {
			t.Fatal("stream did not flush before cancellation")
		}
		probe := func(want int) {
			t.Helper()
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest("GET", "/probe", nil))
			if w.Code != want {
				t.Fatalf("probe status = %d, want %d", w.Code, want)
			}
		}
		probe(http.StatusServiceUnavailable)
		cancel()
		synctest.Wait()
		probe(http.StatusNoContent)
	})
}
