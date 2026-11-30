package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/x/gateway"
	"github.com/birdordev/plumego/x/gateway/discovery"

	consolehttp "with-cloud-manager/app/handlers/console"
)

const ingressUpstreamVar = "CLOUD_MANAGER_INGRESS_UPSTREAM"

func runAPIIngress(ctx context.Context, getenv func(string) string) error {
	app, closeIngress, err := newAPIIngress(getenv)
	if err != nil {
		return err
	}
	defer closeIngress()
	return app.RunContext(ctx, 10*time.Second)
}

func newAPIIngress(getenv func(string) string) (*core.App, func(), error) {
	console, err := loadConsoleIngress(getenv)
	if err != nil {
		return nil, nil, err
	}
	address := getenv(ingressUpstreamVar)
	if address == "" {
		address = "http://api:8096"
		if console != nil {
			address = "https://api:8096"
		}
	}
	upstream, err := url.Parse(address)
	invalid := errors.New(ingressUpstreamVar + " requires an HTTP(S) origin with an explicit port")
	if err != nil || (upstream.Scheme != "http" && upstream.Scheme != "https") ||
		upstream.Hostname() == "" || upstream.User != nil || upstream.Opaque != "" ||
		(upstream.Path != "" && upstream.Path != "/") || upstream.RawPath != "" ||
		upstream.RawQuery != "" || upstream.ForceQuery || upstream.Fragment != "" {
		return nil, nil, invalid
	}
	port, err := strconv.ParseUint(upstream.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil, nil, invalid
	}
	transport, err := ingressTransport(upstream, getenv("CLOUD_MANAGER_INGRESS_UPSTREAM_CA"))
	if err != nil {
		return nil, nil, err
	}
	modifyRequest := resetIngressForwarding
	if console != nil {
		if transport.TLSClientConfig == nil {
			return nil, nil, errors.New("console ingress requires an HTTPS upstream")
		}
		transport.TLSClientConfig.Certificates = []tls.Certificate{console.upstreamClient}
		modifyRequest = consoleIngressRequest
	}

	resolver, err := discovery.NewDNS(discovery.DNSConfig{Scheme: upstream.Scheme, Port: int(port)})
	if err != nil {
		return nil, nil, err
	}
	proxy, err := gateway.NewGateway(gateway.GatewayConfig{
		Discovery:            resolver,
		ServiceName:          upstream.Hostname(),
		Transport:            transport,
		RequireInitialHealth: true,
		HealthCheck:          &gateway.HealthCheckConfig{Path: "/readyz", Interval: 2 * time.Second, Timeout: 2 * time.Second},
		PreserveHost:         true,
		ModifyRequest:        modifyRequest,
		WebSocketEnabled:     console != nil,
	})
	if err != nil {
		_ = resolver.Close()
		return nil, nil, err
	}
	closeIngress := func() {
		proxy.Close()
		_ = resolver.Close()
	}

	cfg := core.DefaultConfig()
	cfg.Addr = apiListenAddress(getenv)
	cfg.WriteTimeout = 35 * time.Second
	cfg.Router.MethodNotAllowed = true
	if console != nil {
		cfg.TLS = console.listenerTLS
	}
	server := core.New(cfg, core.AppDependencies{})
	var application http.Handler = proxy
	if console != nil {
		application = console.requireProxy(proxy, server.Logger())
	}
	if err := errors.Join(
		server.Any("/v1/*path", application),
		server.Get("/openapi.json", application),
		server.Get("/readyz", proxy),
		server.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })),
	); err != nil {
		closeIngress()
		return nil, nil, err
	}
	if console != nil {
		if err := console.configure(server, application); err != nil {
			closeIngress()
			return nil, nil, err
		}
	}
	return server, closeIngress, nil
}

func ingressTransport(upstream *url.URL, caFile string) (*gateway.TransportConfig, error) {
	transport := gateway.DefaultTransportConfig()
	transport.DialTimeout = 2 * time.Second
	transport.TLSHandshakeTimeout = 2 * time.Second
	if upstream.Scheme == "http" {
		if caFile != "" {
			return nil, errors.New("CLOUD_MANAGER_INGRESS_UPSTREAM_CA requires an HTTPS upstream")
		}
		return transport, nil
	}
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: upstream.Hostname()}
	if caFile == "" {
		return transport, nil
	}
	data, err := os.ReadFile(caFile)
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(data) {
		return nil, errors.New("CLOUD_MANAGER_INGRESS_UPSTREAM_CA must be a readable PEM certificate bundle")
	}
	transport.TLSClientConfig.RootCAs = roots
	return transport, nil
}

func resetIngressForwarding(r *http.Request) error {
	r.Header.Del("Cookie")
	r.Header.Del(consolehttp.ConsoleSubjectHeader)
	return resetIngressForwardedHeaders(r)
}

func resetIngressForwardedHeaders(r *http.Request) error {
	r.Header.Del("Forwarded")
	r.Header.Del("X-Real-IP")
	for name := range r.Header {
		if strings.HasPrefix(name, "X-Forwarded-") {
			delete(r.Header, name)
		}
	}
	return gateway.AddForwardedHeaders()(r)
}
