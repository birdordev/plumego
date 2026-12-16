package delivery

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComposeVersionHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			if _, err := w.Write([]byte("v1\r\n")); err != nil {
				t.Error(err)
			}
		case "/other":
			if _, err := w.Write([]byte("v2\n")); err != nil {
				t.Error(err)
			}
		case "/redirect":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/empty":
			w.WriteHeader(http.StatusNoContent)
		case "/large":
			if _, err := w.Write([]byte("v1" + strings.Repeat(" ", 200))); err != nil {
				t.Error(err)
			}
		default:
			if _, err := w.Write([]byte("private response")); err != nil {
				t.Error(err)
			}
		}
	}))
	defer server.Close()
	target := testTarget()
	target.Port = server.Listener.Addr().(*net.TCPAddr).Port
	app := testApp()
	app.ReadinessVersion = "v1"
	if app.Validate() == nil {
		t.Fatal("static template cannot attest a release")
	}
	app.Template, app.Title = "web", ""
	for _, path := range []string{"/ok", "/other", "/wrong", "/empty", "/redirect", "/large"} {
		app.HealthPath = path
		got, err := CheckHealth(t.Context(), ComposeBundle{Application: app, Target: target})
		if errors.Is(err, ErrComposeVersionMismatch) != (path == "/other") {
			t.Fatalf("incorrect mismatch classification for %s: %v", path, err)
		}
		if got.Healthy != (path == "/ok") || (err == nil) != got.Healthy || err != nil && strings.Contains(err.Error(), "private response") {
			t.Fatalf("version health %s: %v %v", path, got, err)
		}
	}
	app.ReadinessVersion = ""
	if got, err := CheckHealth(t.Context(), ComposeBundle{Application: app, Target: target}); err != nil || !got.Healthy {
		t.Fatal("legacy health changed", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := CheckComposeVersion(ctx, target.Port, "/ok", "v1"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
