package cloudtest

import (
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider/kubernetes"
)

type liveKubernetesPatchTraffic struct {
	patches  atomic.Int32
	dropped  atomic.Int32
	dropNext atomic.Bool
}

func liveKubernetesPatchResponseLoss(t *testing.T, config kubernetes.Config, transport http.RoundTripper,
	targetPath string,
) (kubernetes.Config, *liveKubernetesPatchTraffic) {
	t.Helper()
	upstream, err := url.Parse(config.Endpoint)
	if err != nil {
		t.Fatal("invalid Kubernetes acceptance endpoint")
	}
	wire := new(liveKubernetesPatchTraffic)
	wire.dropNext.Store(true)
	drop := errors.New("discard the accepted PATCH response")
	proxy := &httputil.ReverseProxy{
		Rewrite:   func(req *httputil.ProxyRequest) { req.SetURL(upstream) },
		Transport: transport,
		ModifyResponse: func(response *http.Response) error {
			if response.Request.Method == http.MethodPatch && response.StatusCode == http.StatusOK &&
				wire.dropNext.Swap(false) {
				wire.dropped.Add(1)
				return drop
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, drop) {
				panic(http.ErrAbortHandler)
			}
			http.Error(w, "Kubernetes test upstream unavailable", http.StatusBadGateway)
		},
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			wire.patches.Add(1)
			if r.URL.Path != targetPath {
				t.Error("acceptance attempted to patch an unexpected Kubernetes object")
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	config.Endpoint = server.URL
	config.CA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	return config, wire
}
