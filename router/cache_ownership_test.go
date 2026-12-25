package router

import (
	"context"
	"net/http"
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
			got := r.cachedMatchParts(m, p, nil, tc.escaped)
			if got == nil || r.cachedMatchParts(m, p, nil, tc.escaped) != got {
				t.Fatal("missing cached match")
			}
			key := r.state.matchCache.ring[0]
			ctx := contract.WithRouteState(context.Background(), &got.routeState)
			param := contract.RequestParamFromContext(ctx, tc.param)
			if key.method != m || key.path != p || got.RouteMethod != method || param != tc.want {
				t.Fatal("changed match")
			}
			// Compare backing addresses without dereferencing or modifying the strings.
			for _, s := range []string{key.method, key.path, got.RouteMethod, param} {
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
