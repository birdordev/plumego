package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTraversalBacktracksBeforeCapturing(t *testing.T) {
	for _, frozen := range []bool{false, true} {
		t.Run(fmt.Sprintf("frozen=%t", frozen), func(t *testing.T) {
			r := NewRouter(WithMethodNotAllowed(true))
			if err := r.EnableEscapedPathSegments(); err != nil {
				t.Fatal(err)
			}
			const prefix = "/:a/:b/:c/:d/:e/:f/:g/:h"
			mustAddRoute(r, "GET", prefix+"/fixed/:unused/dead", http.NotFoundHandler())
			mustAddRoute(r, "GET", prefix+"/:i/*tail", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				for key, want := range map[string]string{"a": "1", "b": "2", "c": "3", "d": "4", "e": "5", "f": "6", "g": "7", "h": "8", "i": "fixed", "tail": "x/y/live", "unused": ""} {
					if got := Param(req, key); got != want {
						t.Errorf("%s=%q, want %q", key, got, want)
					}
				}
				w.WriteHeader(204)
			}))
			if frozen {
				r.Freeze()
			}
			for _, tc := range []struct {
				method, path string
				status       int
				allow        string
			}{
				{"GET", "fixed/x%2Fy/live/", 204, ""},
				{"GET", "fixed/x%2Fy/live", 204, ""},
				{"POST", "fixed/x%2Fy/live", 405, "GET, HEAD"},
				{"GET", "fixed//live", 404, ""},
				{"POST", "fixed//live", 404, ""},
			} {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(tc.method, "/1/2/3/4/5/6/7/8/"+tc.path, nil))
				if w.Code != tc.status || w.Header().Get("Allow") != tc.allow {
					t.Fatalf("%s %s: status=%d allow=%q", tc.method, tc.path, w.Code, w.Header().Get("Allow"))
				}
			}
		})
	}
}

// BenchmarkTraversal isolates uncached trie work from HTTP and cache costs.
func BenchmarkTraversal(b *testing.B) {
	r := NewRouter()
	for _, pattern := range []string{"/users/:id", "/files/*tail", "/docs/fixed/:id/dead", "/docs/:id/*rest"} {
		if err := r.AddRoute("GET", pattern, http.NotFoundHandler()); err != nil {
			b.Fatal(err)
		}
	}
	r.Freeze()
	deep := strings.Repeat("/part", 1024)
	for _, tc := range []struct{ name, path, want string }{
		{"param", "/users/42", "/users/:id"},
		{"backtrack", "/docs/fixed/42/live", "/docs/:id/*rest"},
		{"early-miss", "/missing" + deep, ""},
		{"wildcard", "/files" + deep, "/files/*tail"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				got := r.matchRoute("GET", tc.path)
				if (got == nil) != (tc.want == "") || got != nil && got.RoutePattern != tc.want {
					b.Fatal("unexpected route")
				}
			}
		})
	}
}

func TestAllowSharedPrefixAndDynamicFallback(t *testing.T) {
	r := NewRouter(WithMethodNotAllowed(true))
	if err := r.EnableEscapedPathSegments(); err != nil {
		t.Fatal(err)
	}
	for _, route := range [][2]string{
		{"GET", "/docs/fixed/dead"}, {"GET", "/:group/:page/live"},
		{"PUT", "/docs/fixed/live"}, {"HEAD", "/docs/fixed/live"},
		{"PATCH", "/docs"}, {"POST", "/"}, {"GET", "/"},
	} {
		mustAddRoute(r, route[0], route[1], http.NotFoundHandler())
	}
	for _, freeze := range []bool{false, true} {
		if freeze {
			r.Freeze()
		}
		for path, want := range map[string]string{
			"/": "GET, HEAD, POST", "/docs": "PATCH", "/%64ocs/fixed/live": "GET, HEAD, PUT",
			"/docs/fixed/dead": "GET, HEAD", "/other/fixed/live": "GET, HEAD",
			"/docs/fixed/lively": "", "/docs/fixed/live/extra": "", "/docs//fixed/live": "",
		} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("DELETE", path, nil))
			status := 405
			if want == "" {
				status = 404
			}
			if got := w.Header().Get("Allow"); got != want || w.Code != status {
				t.Fatalf("freeze=%t path=%s: got %d %q, want %d %q", freeze, path, w.Code, got, status, want)
			}
		}
	}
}
