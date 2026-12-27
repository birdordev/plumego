package orders_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/middleware/httpmetrics"
	"github.com/birdordev/plumego/middleware/timeout"
	"github.com/birdordev/plumego/x/openapi"
	"with-sql/internal/orders"
)

type orderObservations struct {
	paths    []string
	statuses []int
}

func (o *orderObservations) ObserveHTTP(_ context.Context, _, path string, status, _ int, _ time.Duration) {
	o.paths = append(o.paths, path)
	o.statuses = append(o.statuses, status)
}

func TestOrderRouteContracts(t *testing.T) {
	f := setup(t)
	if err := f.service.RegisterCancellation(f.app); err != nil {
		t.Fatal(err)
	}
	if err := orders.MigrateJobs(t.Context(), f.db); err != nil {
		t.Fatal(err)
	}
	if err := f.service.RegisterJobs(f.app); err != nil {
		t.Fatal(err)
	}
	hints := map[string]openapi.Op{}
	for _, key := range []string{"GET /orgs/:org/orders/:id", "GET /orgs/:org/admin/orders/:id", "POST /orgs/:org/orders/:id/cancel", "GET /orgs/:org/orders/:id/job", "POST /orgs/:org/orders/:id/job"} {
		responses := map[string]openapi.Response{}
		for _, code := range []int{200, 400, 401, 404, 500} {
			responses[strconv.Itoa(code)] = openapi.Response{Description: http.StatusText(code)}
		}
		if strings.HasPrefix(key, "POST") {
			responses["403"] = openapi.Response{Description: "Forbidden"}
			responses["409"] = openapi.Response{Description: "Conflict"}
		}
		hints[key] = openapi.Op{Responses: responses}
	}
	routes := f.app.Routes()
	generator := openapi.New()
	doc, err := generator.GenerateStrict(routes, hints)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, method, actor string
		status              int
	}{
		{"/orgs/{org}/orders/{id}", "GET", "alice", 200},
		{"/orgs/{org}/admin/orders/{id}", "GET", "", 401},
		{"/orgs/{org}/orders/{id}/job", "GET", "bob", 404},
		{"/orgs/{org}/orders/{id}/job", "POST", "reader", 403},
		{"/orgs/{org}/orders/{id}/job", "POST", "alice", 200},
		{"/orgs/{org}/orders/{id}/job", "GET", "alice", 200},
		{"/orgs/{org}/orders/{id}/cancel", "POST", "reader", 403},
		{"/orgs/{org}/orders/{id}/cancel", "POST", "alice", 200},
	} {
		item := doc.Paths[tc.path]
		op := item.Get
		if tc.method == "POST" {
			op = item.Post
		}
		if op == nil || len(op.Parameters) != 2 {
			t.Fatalf("operation %s %s: %+v", tc.method, tc.path, op)
		}
		for i, name := range []string{"org", "id"} {
			p := op.Parameters[i]
			if p.Name != name || !p.Required || p.In != "path" {
				t.Fatalf("parameter: %+v", p)
			}
		}
		path := strings.NewReplacer("{org}", "red", "{id}", "1").Replace(tc.path)
		got := f.request(tc.method, path, tc.actor)
		if got.Code != tc.status || op.Responses[strconv.Itoa(got.Code)].Description == "" {
			t.Fatalf("%s: %d", path, got.Code)
		}
	}
	delete(hints, "POST /orgs/:org/orders/:id/cancel")
	if _, err := generator.GenerateStrict(routes, hints); err == nil || !strings.Contains(err.Error(), "cancel") {
		t.Fatalf("missing contract: %v", err)
	}
}

func TestOrderIsolationAndBoundedMetrics(t *testing.T) {
	f := setup(t)
	if err := f.service.RegisterCancellation(f.app); err != nil {
		t.Fatal(err)
	}
	obs := &orderObservations{}
	h := httpmetrics.MiddlewareWithRouteLabels(obs)(timeout.Middleware(timeout.Config{Timeout: time.Minute})(f.app))
	for i, path := range []string{"/orgs/red/orders/1", "/orgs/red/orders/1/cancel"} {
		r := httptest.NewRequest([]string{"GET", "POST"}[i], path, nil)
		r.Header.Set("Authorization", "Bearer fixture-private-marker")
		r = r.WithContext(context.WithValue(r.Context(), actorKey{}, "bob"))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != 404 || len(obs.paths) != i+1 || obs.statuses[i] != 404 || strings.Contains(obs.paths[i], "red") || strings.Contains(obs.paths[i], "/1") || strings.Contains(obs.paths[i], "fixture-private-marker") || strings.Contains(rec.Body.String(), "fixture-private-marker") {
			t.Fatalf("rejection %d: %+v", rec.Code, obs)
		}
	}
	if got := f.request("GET", "/orgs/red/orders/1", "alice"); !strings.Contains(got.Body.String(), "open") {
		t.Fatal(got.Body)
	}
}

func TestOrderTimeoutDiscardsLateResponse(t *testing.T) {
	f := setup(t)
	synctest.Test(t, func(t *testing.T) {
		app := core.New(core.DefaultConfig(), core.AppDependencies{})
		service := f.service
		service.Identify = func(r *http.Request) (string, bool) { <-r.Context().Done(); return "", false }
		if err := service.Register(app); err != nil {
			t.Fatal(err)
		}
		obs := &orderObservations{}
		h := httpmetrics.MiddlewareWithRouteLabels(obs)(timeout.Middleware(timeout.Config{Timeout: time.Second})(app))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/orgs/red/orders/123456", nil))
		synctest.Wait()
		if rec.Code != 504 || strings.Contains(rec.Body.String(), "order request failed") || len(obs.paths) != 1 || obs.statuses[0] != 504 || strings.Contains(obs.paths[0], "123456") {
			t.Fatalf("timeout: %d %s %+v", rec.Code, rec.Body, obs)
		}
	})
}
