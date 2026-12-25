package benchmark_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/birdordev/plumego/router"
	"github.com/gin-gonic/gin"
	"github.com/go-chi/chi/v5"
	"github.com/labstack/echo/v4"
)

func init() {
	gin.SetMode(gin.ReleaseMode)
}

// ---------------------------------------------------------------------------
// Route shape benchmarks — static / single-param / multi-param
// ---------------------------------------------------------------------------

func BenchmarkRouterStatic(b *testing.B) {
	benchmarkRouteMatch(b, routeBenchCase{
		name:        "static",
		requestPath: "/assets/health",
		plumegoPath: "/assets/health",
		chiPath:     "/assets/health",
		ginPath:     "/assets/health",
		echoPath:    "/assets/health",
	})
}

func BenchmarkRouterSingleParam(b *testing.B) {
	benchmarkRouteMatch(b, routeBenchCase{
		name:        "single-param",
		requestPath: "/users/12345",
		plumegoPath: "/users/:id",
		chiPath:     "/users/{id}",
		ginPath:     "/users/:id",
		echoPath:    "/users/:id",
	})
}

func BenchmarkRouterMultiParam(b *testing.B) {
	benchmarkRouteMatch(b, routeBenchCase{
		name:        "multi-param",
		requestPath: "/orgs/acme/users/42/repos/plumego",
		plumegoPath: "/orgs/:org/users/:userID/repos/:repo",
		chiPath:     "/orgs/{org}/users/{userID}/repos/{repo}",
		ginPath:     "/orgs/:org/users/:userID/repos/:repo",
		echoPath:    "/orgs/:org/users/:userID/repos/:repo",
	})
}

// ---------------------------------------------------------------------------
// Route table scale benchmarks — 100 and 500 routes
// ---------------------------------------------------------------------------

func BenchmarkRouterScale100(b *testing.B) {
	benchmarkRouteScale(b, 100)
}

func BenchmarkRouterScale500(b *testing.B) {
	benchmarkRouteScale(b, 500)
}

// ---------------------------------------------------------------------------
// Parallel throughput benchmarks — single-param route under concurrent load
// ---------------------------------------------------------------------------

func BenchmarkRouterParallelPlumego(b *testing.B) {
	r := newPlumegoRouter(b, "/users/:id")
	req := httptest.NewRequest(http.MethodGet, "/users/12345", nil)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
		}
	})
}

func BenchmarkRouterParallelChi(b *testing.B) {
	r := chi.NewRouter()
	r.Method(http.MethodGet, "/users/{id}", benchmarkNoOpHandler())
	req := httptest.NewRequest(http.MethodGet, "/users/12345", nil)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
		}
	})
}

func BenchmarkRouterParallelGin(b *testing.B) {
	r := gin.New()
	r.GET("/users/:id", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	req := httptest.NewRequest(http.MethodGet, "/users/12345", nil)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
		}
	})
}

func BenchmarkRouterParallelEcho(b *testing.B) {
	e := echo.New()
	e.GET("/users/:id", func(c echo.Context) error { return c.NoContent(http.StatusNoContent) })
	req := httptest.NewRequest(http.MethodGet, "/users/12345", nil)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
		}
	})
}

// ---------------------------------------------------------------------------
// Not-found (404) overhead benchmarks
// ---------------------------------------------------------------------------

func BenchmarkRouterNotFoundPlumego(b *testing.B) {
	r := newPlumegoRouter(b, "/users/:id")
	runHandlerBenchmark(b, r, "/nonexistent/path", http.StatusNotFound)
}

func BenchmarkRouterNotFoundChi(b *testing.B) {
	r := chi.NewRouter()
	r.Method(http.MethodGet, "/users/{id}", benchmarkNoOpHandler())
	runHandlerBenchmark(b, r, "/nonexistent/path", http.StatusNotFound)
}

func BenchmarkRouterNotFoundGin(b *testing.B) {
	r := gin.New()
	r.GET("/users/:id", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	runHandlerBenchmark(b, r, "/nonexistent/path", http.StatusNotFound)
}

func BenchmarkRouterNotFoundEcho(b *testing.B) {
	e := echo.New()
	e.GET("/users/:id", func(c echo.Context) error { return c.NoContent(http.StatusNoContent) })
	runHandlerBenchmark(b, e, "/nonexistent/path", http.StatusNotFound)
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

type routeBenchCase struct {
	name        string
	requestPath string
	plumegoPath string
	chiPath     string
	ginPath     string
	echoPath    string
}

func benchmarkRouteMatch(b *testing.B, tc routeBenchCase) {
	b.Helper()

	b.Run("plumego", func(b *testing.B) {
		r := newPlumegoRouter(b, tc.plumegoPath)
		runHandlerBenchmark(b, r, tc.requestPath, http.StatusNoContent)
	})

	b.Run("chi", func(b *testing.B) {
		r := chi.NewRouter()
		r.Method(http.MethodGet, tc.chiPath, benchmarkNoOpHandler())
		runHandlerBenchmark(b, r, tc.requestPath, http.StatusNoContent)
	})

	b.Run("gin", func(b *testing.B) {
		r := gin.New()
		r.GET(tc.ginPath, func(c *gin.Context) { c.Status(http.StatusNoContent) })
		runHandlerBenchmark(b, r, tc.requestPath, http.StatusNoContent)
	})

	b.Run("echo", func(b *testing.B) {
		e := echo.New()
		e.GET(tc.echoPath, func(c echo.Context) error { return c.NoContent(http.StatusNoContent) })
		runHandlerBenchmark(b, e, tc.requestPath, http.StatusNoContent)
	})
}

// scaleHandler checks the selected resource and the extracted parameter.
func scaleHandler(t testing.TB, framework string, n int) http.Handler {
	t.Helper()
	var handler http.Handler
	var add func(string, func(http.ResponseWriter, *http.Request, string))
	switch framework {
	case "plumego", "frozen":
		r := router.NewRouter()
		handler = r
		add = func(prefix string, check func(http.ResponseWriter, *http.Request, string)) {
			if err := r.AddRoute("GET", prefix+":id", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { check(w, req, router.Param(req, "id")) })); err != nil {
				t.Fatal(err)
			}
		}
		if framework == "frozen" {
			defer r.Freeze()
		}
	case "chi":
		r := chi.NewRouter()
		handler = r
		add = func(prefix string, check func(http.ResponseWriter, *http.Request, string)) {
			r.Get(prefix+"{id}", func(w http.ResponseWriter, req *http.Request) { check(w, req, chi.URLParam(req, "id")) })
		}
	case "gin":
		r := gin.New()
		handler = r
		add = func(prefix string, check func(http.ResponseWriter, *http.Request, string)) {
			r.GET(prefix+":id", func(c *gin.Context) { check(c.Writer, c.Request, c.Param("id")) })
		}
	case "echo":
		r := echo.New()
		handler = r
		add = func(prefix string, check func(http.ResponseWriter, *http.Request, string)) {
			r.GET(prefix+":id", func(c echo.Context) error { check(c.Response(), c.Request(), c.Param("id")); return nil })
		}
	default:
		t.Fatal(framework)
	}
	for i := range n {
		prefix := resourcePrefix(i)
		add(prefix, func(w http.ResponseWriter, req *http.Request, id string) {
			if len(req.URL.Path) <= len(prefix) || req.URL.Path[:len(prefix)] != prefix || req.URL.Path[len(prefix):] != id {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	return handler
}

func resourcePrefix(i int) string { return "/api/v1/resource" + strconv.Itoa(i) + "/items/" }

func TestScaleRoutes(t *testing.T) {
	for _, framework := range []string{"plumego", "frozen", "chi", "gin", "echo"} {
		for _, n := range []int{100, 500} {
			h := scaleHandler(t, framework, n)
			for _, i := range []int{0, n - 1, n} {
				for _, id := range []string{"42", "12345"} {
					rec := httptest.NewRecorder()
					h.ServeHTTP(rec, httptest.NewRequest("GET", resourcePrefix(i)+id, nil))
					want := 204
					if i == n {
						want = 404
					}
					if rec.Code != want {
						t.Fatalf("%s resource %d: got %d want %d", framework, i, rec.Code, want)
					}
				}
			}
		}
	}
}

func benchmarkRouteScale(b *testing.B, n int) {
	for _, framework := range []string{"plumego", "frozen", "chi", "gin", "echo"} {
		for _, count := range []int{1, 256} {
			for _, mode := range []string{"dispatch", "construct"} {
				b.Run(framework+"/"+strconv.Itoa(count)+"/"+mode, func(b *testing.B) {
					h := scaleHandler(b, framework, n)
					requests := make([]*http.Request, count)
					for i := range requests {
						requests[i] = httptest.NewRequest("GET", resourcePrefix(n-1)+strconv.Itoa(1000+i), nil)
					}
					w := httptest.NewRecorder()
					b.ReportAllocs()
					i := 0
					for b.Loop() {
						req := requests[i%count]
						i++
						if mode == "construct" {
							req = httptest.NewRequest("GET", req.URL.Path, nil)
							w = httptest.NewRecorder()
						} else {
							*w = httptest.ResponseRecorder{Body: w.Body}
							w.Body.Reset()
						}
						h.ServeHTTP(w, req)
						if w.Code != 204 {
							b.Fatal(w.Code)
						}
					}
				})
			}
		}
	}
}

func runHandlerBenchmark(b *testing.B, h http.Handler, requestPath string, wantStatus int) {
	b.Helper()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, requestPath, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			b.Fatalf("unexpected status: got %d want %d", rec.Code, wantStatus)
		}
	}
}

func benchmarkNoOpHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
}

func newPlumegoRouter(b *testing.B, path string) *router.Router {
	b.Helper()
	r := router.NewRouter()
	if err := r.AddRoute(http.MethodGet, path, benchmarkNoOpHandler()); err != nil {
		b.Fatalf("add route %s: %v", path, err)
	}
	return r
}
