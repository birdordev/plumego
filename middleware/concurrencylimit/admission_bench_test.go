package concurrencylimit

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func BenchmarkDirectAdmission(b *testing.B) {
	h := Middleware(Config{MaxConcurrent: 64})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		w := httptest.NewRecorder()
		for pb.Next() {
			h.ServeHTTP(w, req)
		}
	})
}
