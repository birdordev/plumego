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

type liveKubernetesMutationTraffic struct {
	requests  atomic.Int32
	dropped   atomic.Int32
	throttled atomic.Int32
	dropNext  atomic.Bool
}

func liveKubernetesResponseLoss(t *testing.T, config kubernetes.Config, transport http.RoundTripper,
	targets map[string]string,
) (kubernetes.Config, map[string]*liveKubernetesMutationTraffic) {
	t.Helper()
	upstream, err := url.Parse(config.Endpoint)
	if err != nil {
		t.Fatal("invalid Kubernetes acceptance endpoint")
	}
	wires := make(map[string]*liveKubernetesMutationTraffic, len(targets))
	for method := range targets {
		wire := new(liveKubernetesMutationTraffic)
		wire.dropNext.Store(true)
		wires[method] = wire
	}
	drop := errors.New("discard the accepted Kubernetes mutation response")
	proxy := &httputil.ReverseProxy{
		Rewrite:   func(req *httputil.ProxyRequest) { req.SetURL(upstream) },
		Transport: transport,
		ModifyResponse: func(response *http.Response) error {
			method := response.Request.Method
			if target, observed := targets[method]; !observed || response.Request.URL.Path != target {
				return nil
			}
			wire := wires[method]
			switch response.StatusCode {
			case http.StatusTooManyRequests:
				wire.throttled.Add(1)
			case http.StatusOK, http.StatusCreated:
				if wire.dropNext.Swap(false) {
					wire.dropped.Add(1)
					return drop
				}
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
		// 身份与权限自检使用 POST，且不会写入受测的工作负载或节点。
		verification := r.Method == http.MethodPost && (r.URL.Path == "/apis/authentication.k8s.io/v1/selfsubjectreviews" ||
			r.URL.Path == "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews")
		if targetPath, observed := targets[r.Method]; observed && !verification {
			if r.URL.Path != targetPath {
				t.Error("acceptance attempted to mutate an unexpected Kubernetes object")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			wires[r.Method].requests.Add(1)
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	config.Endpoint = server.URL
	config.CA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	return config, wires
}
