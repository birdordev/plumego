package app

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/birdordev/plumego/core"
	plumelog "github.com/birdordev/plumego/log"

	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
)

type consoleIngress struct {
	listenerTLS    core.TLSConfig
	proxyDNS       string
	proxyRoots     *x509.CertPool
	upstreamClient tls.Certificate
}

func loadConsoleIngress(getenv func(string) string) (*consoleIngress, error) {
	switch getenv("CLOUD_MANAGER_INGRESS_MODE") {
	case "", "api":
		return nil, nil
	case "console":
	default:
		return nil, errors.New("CLOUD_MANAGER_INGRESS_MODE must be api or console")
	}
	front := core.TLSConfig{
		Enabled:  true,
		CertFile: getenv("CLOUD_MANAGER_CONSOLE_CERT"),
		KeyFile:  getenv("CLOUD_MANAGER_CONSOLE_KEY"),
	}
	proxyDNS := getenv("CLOUD_MANAGER_CONSOLE_PROXY_DNS")
	if front.CertFile == "" || front.KeyFile == "" || !identity.ValidBrowserIdentityValue(proxyDNS) || strings.ContainsAny(proxyDNS, "*/:") {
		return nil, errors.New("console ingress requires a listener certificate, private key and exact OIDC proxy DNS identity")
	}
	data, err := os.ReadFile(getenv("CLOUD_MANAGER_CONSOLE_PROXY_CA"))
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(data) {
		return nil, errors.New("CLOUD_MANAGER_CONSOLE_PROXY_CA must be a readable PEM certificate bundle")
	}
	client, err := tls.LoadX509KeyPair(getenv("CLOUD_MANAGER_INGRESS_UPSTREAM_CERT"), getenv("CLOUD_MANAGER_INGRESS_UPSTREAM_KEY"))
	if err != nil {
		return nil, errors.New("console ingress requires a valid upstream client certificate and private key")
	}
	return &consoleIngress{listenerTLS: front, proxyDNS: proxyDNS, proxyRoots: roots, upstreamClient: client}, nil
}

func (c *consoleIngress) configure(app *core.App, handler http.Handler) error {
	if err := errors.Join(app.Get("/console", handler), app.Any("/console/*path", handler)); err != nil {
		return err
	}
	if err := app.Prepare(); err != nil {
		return err
	}
	server, err := app.Server()
	if err != nil {
		return err
	}
	// 探针可经回环 TLS 调用，业务路由仍必须通过 OIDC 代理身份校验。
	server.TLSConfig.ClientAuth = tls.VerifyClientCertIfGiven
	server.TLSConfig.ClientCAs = c.proxyRoots
	return nil
}

func (c *consoleIngress) requireProxy(next http.Handler, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 ||
			!slices.Contains(r.TLS.PeerCertificates[0].DNSNames, c.proxyDNS) {
			w.Header().Set("Cache-Control", "no-store")
			transport.WriteAccountError(w, r, identity.ErrForbidden, logger)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func consoleIngressRequest(r *http.Request) error {
	path := r.URL.Path
	sessionRead := path == "/console/session" && (r.Method == http.MethodGet || r.Method == http.MethodHead)
	sessionWrite := (path == "/console/login" || path == "/console/logout") && r.Method == http.MethodPost
	browserAPI := strings.HasPrefix(path, "/v1/") && len(r.Header.Values("Authorization")) == 0
	if !sessionRead && !sessionWrite && !browserAPI {
		r.Header.Del(consolehttp.ConsoleSubjectHeader)
	}
	if path == "/readyz" {
		r.Header.Del("Cookie")
		r.Header.Del("Authorization")
	}
	return resetIngressForwardedHeaders(r)
}
