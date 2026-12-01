package routers

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/app/models"
)

func TestProjectReadBuildRevision(t *testing.T) {
	revision := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, method, path string
		wantRevision       []string
		status             int
	}{
		{"asset-read", http.MethodGet, "/v1/tenants/example/projects/ops/assets", []string{revision}, http.StatusOK},
		{"event-stream", http.MethodGet, "/v1/tenants/example/projects/ops/operations/op/events/stream", []string{revision}, http.StatusOK},
		{"denied-console", http.MethodGet, "/v1/tenants/example/projects/ops/console-grants/grant", []string{revision}, http.StatusForbidden},
		{"head", http.MethodHead, "/v1/tenants/example/projects/ops/assets", []string{revision}, http.StatusOK},
		{"write-receipt", http.MethodPost, "/v1/tenants/example/projects/ops/operation-batches", nil, http.StatusAccepted},
		{"health", http.MethodGet, "/healthz", nil, http.StatusOK},
		{"similar-prefix", http.MethodGet, "/v1/tenants-portal", nil, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := projectReadBuildRevision(revision)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				if tc.name == "event-stream" {
					if err := http.NewResponseController(w).Flush(); err != nil {
						t.Fatal(err)
					}
				}
			}))
			output := httptest.NewRecorder()
			handler.ServeHTTP(output, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil))
			response := output.Result()
			defer func() { _ = response.Body.Close() }()
			if response.StatusCode != tc.status || !slices.Equal(response.Header.Values(models.BuildRevisionHeader), tc.wantRevision) ||
				(tc.name == "event-stream" && !output.Flushed) {
				t.Fatalf("status=%d build=%v flushed=%t", response.StatusCode, response.Header.Values(models.BuildRevisionHeader), output.Flushed)
			}
		})
	}
}
