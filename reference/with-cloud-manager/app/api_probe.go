package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

func apiListenAddress(getenv func(string) string) string {
	if address := getenv("CLOUD_MANAGER_LISTEN_ADDR"); address != "" {
		return address
	}
	return "127.0.0.1:8096"
}

func runAPIProbe(ctx context.Context, kind string, getenv func(string) string) error {
	address, err := apiProbeAddress(apiListenAddress(getenv))
	if err != nil {
		return err
	}
	target := url.URL{Scheme: "http", Host: address, Path: "/readyz"}
	if kind == "live" {
		target.Path = "/healthz"
	}
	transport := &http.Transport{DisableKeepAlives: true}
	if certFile := getenv("CLOUD_MANAGER_CONSOLE_CERT"); certFile != "" {
		target.Scheme = "https"
		transport.TLSClientConfig, err = apiProbeTLSConfig(certFile)
		if err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return errors.New("invalid local API probe request")
	}
	client := http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("API probe could not reach a verified local listener")
	}
	if err := response.Body.Close(); err != nil {
		return errors.New("API probe response could not be closed")
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("API probe returned HTTP %d", response.StatusCode)
	}
	return nil
}

func apiProbeAddress(listen string) (string, error) {
	invalid := errors.New("API probe requires a wildcard or loopback listen address with a nonzero numeric port")
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", invalid
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return "", invalid
	}
	if host == "" || host == "localhost" {
		host = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return "", invalid
	}
	ip = ip.Unmap()
	if ip.IsUnspecified() {
		if ip.Is4() {
			ip = netip.MustParseAddr("127.0.0.1")
		} else {
			ip = netip.IPv6Loopback()
		}
	}
	if !ip.IsLoopback() || ip.Zone() != "" {
		return "", invalid
	}
	return net.JoinHostPort(ip.String(), strconv.FormatUint(number, 10)), nil
}

func apiProbeTLSConfig(certFile string) (*tls.Config, error) {
	invalid := errors.New("API probe requires a valid console server certificate with a DNS or IP identity")
	data, err := os.ReadFile(certFile)
	if err != nil {
		return nil, invalid
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, invalid
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, invalid
	}
	var serverName string
	if len(leaf.DNSNames) != 0 {
		serverName = leaf.DNSNames[0]
		if suffix, ok := strings.CutPrefix(serverName, "*."); ok {
			serverName = "probe." + suffix
		}
	} else if len(leaf.IPAddresses) != 0 {
		serverName = leaf.IPAddresses[0].String()
	}
	if serverName == "" {
		return nil, invalid
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    roots,
		ServerName: serverName,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || !bytes.Equal(state.PeerCertificates[0].Raw, leaf.Raw) {
				return errors.New("API probe server certificate does not match the configured certificate")
			}
			return nil
		},
	}, nil
}
