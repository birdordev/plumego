package delivery

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const tlsIngressRefresh = 250 * time.Millisecond

type ingressServingCertificate struct {
	record ingressCertificate
	pair   *tls.Certificate
}

type tlsIngressSnapshot struct {
	revision string
	sites    map[string]ingressServingCertificate
}

func ServeGatewayTLSIngress(ctx context.Context, path string, out io.Writer) (retErr error) {
	var profile GatewayProfile
	if err := DecodeFile(path, &profile); err != nil || profile.validate() != nil || profile.TLSIngress == nil || profile.Lifecycle != "" {
		return errors.Join(errTLSIngress, err)
	}
	settings := profile.TLSIngress
	root, err := settings.openStateDirectory()
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	scope := profile.tlsIngressScope()
	var active atomic.Pointer[tlsIngressSnapshot]
	active.Store(&tlsIngressSnapshot{sites: make(map[string]ingressServingCertificate)})
	var lastFailure string
	if err := refreshTLSIngress(scope, profile.RootCA, root, &active); err != nil {
		lastFailure = err.Error()
		if _, writeErr := fmt.Fprintln(out, lastFailure); writeErr != nil {
			return errors.Join(err, writeErr)
		}
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if err := settings.checkBackendSocket(); err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, "unix", settings.BackendSocket)
		},
		MaxIdleConnsPerHost: 64, IdleConnTimeout: 90 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	defer transport.CloseIdleConnections()
	backend := &url.URL{Scheme: "http", Host: "localhost"}
	proxy := &httputil.ReverseProxy{Transport: transport, Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(backend)
		r.Out.Host = r.In.Host
		r.SetXForwarded()
		r.Out.Header.Del("X-Real-IP")
		r.Out.Header.Del("X-Forwarded-Port")
	}}
	server := &http.Server{
		Addr: net.JoinHostPort(settings.ListenIP, strconv.Itoa(profile.TLSPort)),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host := r.Host
			if name, _, err := net.SplitHostPort(host); err == nil {
				host = name
			}
			if r.TLS == nil || !strings.EqualFold(host, r.TLS.ServerName) {
				http.Error(w, "site does not match TLS server name", http.StatusMisdirectedRequest)
				return
			}
			proxy.ServeHTTP(w, r)
		}),
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS12, SessionTicketsDisabled: true,
			GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
				cert, ok := active.Load().sites[strings.ToLower(hello.ServerName)]
				if !ok || !time.Now().Before(cert.record.Bundle.ExpiresAt) {
					return nil, errTLSIngress
				}
				return cert.pair, nil
			},
		},
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 64 << 10,
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", server.Addr)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- server.ServeTLS(listener, "", "") }()
	defer func() {
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			retErr = errors.Join(retErr, err, server.Close())
		}
	}()
	tick := time.NewTicker(tlsIngressRefresh)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-done:
			return err
		case <-tick.C:
			err := refreshTLSIngress(scope, profile.RootCA, root, &active)
			if err == nil {
				lastFailure = ""
			} else if message := err.Error(); message != lastFailure {
				lastFailure = message
				if _, writeErr := fmt.Fprintln(out, message); writeErr != nil {
					return errors.Join(err, writeErr)
				}
			}
		}
	}
}

func refreshTLSIngress(scope, rootCA string, root *os.Root, active *atomic.Pointer[tlsIngressSnapshot]) error {
	state, err := readTLSIngressState(root, scope)
	if err != nil {
		return fmt.Errorf("TLS ingress cannot read the active version: %w", err)
	}
	before := active.Load()
	if state.Revision == "" && (before.revision != "" || len(before.sites) != 0) {
		return errors.New("TLS ingress active version file disappeared")
	}
	if state.Revision == before.revision {
		if len(state.Sites) != len(before.sites) {
			return errors.New("TLS ingress certificate set changed without a new revision")
		}
		for domain, record := range state.Sites {
			if before.sites[domain].record != record {
				return errors.New("TLS ingress certificate set changed without a new revision")
			}
		}
		return nil
	}
	roots, _, err := loadGatewayTrust(rootCA)
	if err != nil {
		return errors.New("TLS ingress cannot read the site trust bundle")
	}
	next := &tlsIngressSnapshot{revision: state.Revision, sites: make(map[string]ingressServingCertificate, len(state.Sites))}
	var invalid []string
	for domain, record := range state.Sites {
		prior, cached := before.sites[domain]
		if cached && prior.record == record {
			next.sites[domain] = prior
			continue
		}
		bundle, pair, err := loadGatewayCertificateMaterial(record.Directory, domain, roots, true)
		if err != nil || bundle != record.Bundle {
			invalid = append(invalid, domain)
			if cached {
				next.sites[domain] = prior
			}
			continue
		}
		next.sites[domain] = ingressServingCertificate{record: record, pair: pair}
	}
	if len(invalid) != 0 {
		// 保留前一个已验证版本，并在下一次采样重新核对候选版本。
		next.revision = ""
	}
	active.Store(next)
	if len(invalid) != 0 {
		slices.Sort(invalid)
		return fmt.Errorf("TLS ingress rejected certificate material for %s", strings.Join(invalid, ", "))
	}
	return nil
}
