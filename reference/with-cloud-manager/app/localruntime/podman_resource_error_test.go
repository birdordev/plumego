package localruntime

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type podmanResponseBody struct {
	io.Reader
	closeErr error
}

func (b podmanResponseBody) Close() error { return b.closeErr }

func TestPodmanResourceWriteReportsStatusStreamAndCloseErrors(t *testing.T) {
	closeFailure := errors.New("could not close response")
	const secretFixture = "private-registry-diagnostic"
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		closeErr error
		pull     bool
		want     string
	}{
		{"conflict", 409, secretFixture, closeFailure, false, "HTTP 409"},
		{"pull-error", 200, `{"status":"Pulling"}` + "\n" + `{"error":"` + secretFixture + `"}`, nil, true, "image pull failure"},
		{"oversized", 201, strings.Repeat("x", (4<<20)+1), nil, false, "exceeds the limit"},
		{"success", 200, `{"status":"Pulling"}` + "\n" + `{"status":"Complete"}`, nil, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := resourceEngine{client: &http.Client{Transport: leaseTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodPost || req.URL.Path != "/images/create" {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
				}
				return &http.Response{StatusCode: tc.status, Body: podmanResponseBody{strings.NewReader(tc.body), tc.closeErr}}, nil
			})}}
			err := p.sendResource(t.Context(), http.MethodPost, "/images/create", nil, tc.pull, "")
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), secretFixture) {
				t.Fatalf("unexpected Podman error: %v", err)
			}
			if tc.closeErr != nil && !errors.Is(err, tc.closeErr) {
				t.Fatalf("close failure was lost: %v", err)
			}
		})
	}
}

func TestPodmanResourceReferencesIncludeCreatedContainers(t *testing.T) {
	image, network := strings.Repeat("a", 64), strings.Repeat("b", 64)
	const volume = "kept-data"
	p := resourceEngine{client: &http.Client{Transport: leaseTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/containers/json" || req.URL.RawQuery != "all=1" {
			t.Errorf("list excluded stopped containers or relied on engine filters: %s", req.URL)
		}
		raw := `[{"State":"created","ImageID":"sha256:` + image + `","Mounts":[{"Type":"volume","Name":"` + volume + `"}],` +
			`"NetworkSettings":{"Networks":{"other-name":{"NetworkID":"` + network + `"}}}}]`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})}}
	for _, tc := range []struct{ kind, name, identity string }{
		{"image", "registry.example/site@sha256:" + image, image},
		{"network", "site-net", network},
		{"volume", volume, "creation-digest"},
	} {
		attached, err := p.resourceAttached(t.Context(), engineResourceTarget{kind: tc.kind, name: tc.name}, tc.identity)
		if err != nil || !attached {
			t.Errorf("created container's %s reference was lost: %v", tc.kind, err)
		}
	}
}
