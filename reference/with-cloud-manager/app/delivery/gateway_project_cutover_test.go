package delivery

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type cutoverTransport func(*http.Request) (*http.Response, error)

func (f cutoverTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestProjectCutoverDoesNotRevertChangedGatewayRevision(t *testing.T) {
	t.Parallel()
	g := &Gateway{profile: GatewayProfile{Name: "sites"}, routes: []byte("[]")}
	routePath := g.nativePath()
	g.client = &http.Client{Transport: cutoverTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			t.Fatalf("gateway revision changed before compensation, received %s", req.Method)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Etag": {`"` + routePath + ` newer"`}},
			Body: io.NopCloser(strings.NewReader("[]"))}, nil
	})}
	failure := errors.New("project probe failed")
	err := g.revertProjectCutover(t.Context(), []byte("[]"), `"`+routePath+` cutover"`, failure, nil)
	if !errors.Is(err, failure) || !errors.Is(err, ErrGatewayReleaseIneligible) || errors.Is(err, ErrGatewayProjectCutoverReverted) {
		t.Fatalf("new gateway revision was not preserved: %v", err)
	}
}
