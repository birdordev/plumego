package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unsafe"

	"github.com/birdordev/plumego/contract"
)

func TestCacheOwnsRequestStrings(t *testing.T) {
	for _, tc := range []struct {
		method, route, path, param, want string
		escaped                          bool
	}{
		{"GET", "/users/:id", "/users/42", "id", "42", false},
		{"HEAD", "/users/:id", "/users/42", "id", "42", false},
		{"REPORT", "/files/*tail", "/files/a/b", "tail", "a/b", false},
		{"GET", "/users/:id", "/users/a%2Fb", "id", "a/b", true},
		{"GET", "/:a/:b/:c/:d/:e/:f/:g/:h/:i", "/1/2/3/4/5/6/7/8/9", "i", "9", false},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			r := NewRouter(WithCacheCapacity(1))
			method := tc.method
			if method == "HEAD" {
				method = "GET"
			}
			if err := r.AddRoute(method, tc.route, http.NotFoundHandler()); err != nil {
				t.Fatal(err)
			}
			r.Freeze()
			line := tc.method + " " + tc.path + "?q=" + strings.Repeat("x", 65536)
			m, p := line[:len(tc.method)], line[len(tc.method)+1:len(tc.method)+1+len(tc.path)]
			got := r.cachedMatchParts(m, p, tc.escaped)
			if got == nil || r.cachedMatchParts(m, p, tc.escaped) != got {
				t.Fatal("missing cached match")
			}
			key := r.state.matchCache.ring[0]
			ctx := contract.WithRouteState(context.Background(), &got.routeState)
			param := contract.RequestParamFromContext(ctx, tc.param)
			if key.method != m || key.path != p || got.key != key || param != tc.want {
				t.Fatal("changed match")
			}
			// Compare backing addresses without dereferencing or modifying the strings.
			for _, s := range []string{key.method, key.path, got.key.method, got.key.path, param} {
				for i := 0; i < len(m)+1+len(p); i++ {
					if unsafe.StringData(s) == unsafe.StringData(line[i:]) {
						t.Fatal("cached string aliases request line")
					}
				}
			}
			r.state.matchCache.Clear()
			if contract.RequestParamFromContext(ctx, tc.param) != tc.want {
				t.Fatal("lost retained parameter")
			}
		})
	}
}

func TestAdmissionGeneration(t *testing.T) {
	r := NewRouter(WithCacheCapacity(1))
	if err := r.AddRoute("GET", "/items/:id", http.NotFoundHandler()); err != nil {
		t.Fatal(err)
	}
	r.Freeze()
	cache := r.state.matchCache
	for range 2 {
		first := r.cachedMatch("GET", "/items/1")
		r.cachedMatch("GET", "/items/2")
		if first != r.cachedMatch("GET", "/items/1") {
			t.Fatal("one scan displaced hot match")
		}
		second := r.cachedMatch("GET", "/items/2")
		if second != r.cachedMatch("GET", "/items/2") {
			t.Fatal("repeat was not admitted")
		}
		r.cachedMatch("GET", "/items/1")
		cache.Clear()
	}
}

func TestCacheAdmissionBoundaryPreservesDispatch(t *testing.T) {
	r := NewRouter(WithCacheCapacity(2), WithMethodNotAllowed(true))
	if err := r.EnableEscapedPathSegments(); err != nil {
		t.Fatal(err)
	}
	mustAddRoute(r, "GET", "/items/:id", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-ID", Param(req, "id"))
		w.WriteHeader(http.StatusAccepted)
	}))
	r.Freeze()
	for _, size := range []int{maxCachedDynamicPathBytes, maxCachedDynamicPathBytes + 1} {
		id := strings.Repeat("x", size-len("/items/%2F"))
		path := "/items/" + id + "%2F"
		for range 2 {
			for _, tc := range []struct {
				method, path string
				status       int
				allow, param string
			}{
				{"GET", path, 202, "", id + "/"}, {"HEAD", path, 202, "", id + "/"},
				{"POST", path, 405, "GET, HEAD", ""}, {"GET", path + "/missing", 404, "", ""},
			} {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
				if w.Code != tc.status || w.Header().Get("Allow") != tc.allow || w.Header().Get("X-ID") != tc.param {
					t.Fatalf("size=%d method=%s status=%d allow=%q id length=%d", size, tc.method, w.Code, w.Header().Get("Allow"), len(w.Header().Get("X-ID")))
				}
			}
		}
	}
}
