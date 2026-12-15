//go:build linux || darwin

package apitest

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func makeGatewayFixtureRouteUnmanaged(t *testing.T, socket string) {
	t.Helper()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "unix", socket)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	const url = "http://localhost/config/apps/http/servers/sites/routes"
	send := func(method, body, revision string) ([]byte, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if method == http.MethodPatch {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("If-Match", revision)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, 128<<10))
		if closeErr := response.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("Caddy route fixture %s: status %d, %v", method, response.StatusCode, err)
		}
		return data, response.Header.Get("ETag")
	}
	raw, revision := send(http.MethodGet, "", "")
	var routes []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &routes); err != nil || len(routes) != 1 || revision == "" {
		t.Fatalf("expected a single versioned fixture route: %v", err)
	}
	routes[0]["@id"] = json.RawMessage(`"manual-website-route"`)
	send(http.MethodPatch, workspaceJSON(t, routes), revision)
}
