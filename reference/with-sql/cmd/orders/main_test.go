package main

import (
	"bytes"
	"database/sql"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/security/authn"
	"with-sql/internal/orders"
)

func TestOrderAccessLog(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := orders.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := seed(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	const token = "fixture-private-marker"
	auth := authn.StaticToken(token)
	service := orders.Service{DB: db, Identify: func(r *http.Request) (string, bool) { _, err := auth.Authenticate(r); return "alice", err == nil }}
	app := core.New(core.DefaultConfig(), core.AppDependencies{})
	var out bytes.Buffer
	if err := configureOrders(app, service, log.New(&out, "", 0)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		org, credential string
		code            int
	}{
		{"red", token, 200}, {"blue", token, 404}, {"red", "wrong", 401},
	} {
		out.Reset()
		req := httptest.NewRequest("GET", "/orgs/"+tc.org+"/orders/1", nil)
		req.Header.Set("Authorization", "Bearer "+tc.credential)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		line := out.String()
		if rec.Code != tc.code || strings.Count(line, "\n") != 1 || !strings.Contains(line, `route="/orgs/:org/orders/:id"`) || strings.Contains(line, tc.org) || strings.Contains(line, tc.credential) {
			t.Fatalf("status=%d log=%q", rec.Code, line)
		}
	}
}
