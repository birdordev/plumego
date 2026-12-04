package siteendpoint

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestNetworkPolicyNormalizesAndRejectsAmbiguousRanges(t *testing.T) {
	legacy, err := Parse(nil)
	if err != nil || legacy != nil {
		t.Fatal("omitted policy did not preserve the existing transport")
	}
	for _, entries := range [][]string{{}, {""}, {"127.0.0.1/24"}, {"0.0.0.0/0"}, {"::/0"}, {"::ffff:127.0.0.0/104"}} {
		if _, err := Parse(entries); !errors.Is(err, errInvalidPolicy) {
			t.Errorf("invalid network policy accepted: %v", entries)
		}
	}
	first, err := Parse([]string{"fd00:0000::/64", "10.0.0.0/24", "fd00::/64"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Parse([]string{"10.0.0.0/24", "fd00::/64"})
	if err != nil || !slices.Equal(first, second) {
		t.Fatal("equivalent networks did not yield the same policy")
	}
}

func TestEndpointDialerPinsResolvedAddressAndPreservesTLSName(t *testing.T) {
	const host = "example.com"
	var requests, dials atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.TLS.ServerName != host {
			t.Error("TLS used the resolved address instead of the approved DNS name")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	addr := netip.MustParseAddr(endpoint.Hostname())
	policy, err := Parse([]string{netip.PrefixFrom(addr, addr.BitLen()).String()})
	if err != nil {
		t.Fatal(err)
	}
	var mixed atomic.Bool
	dialer := &net.Dialer{Timeout: time.Second}
	guard := endpointDialer{host: host, port: endpoint.Port(), policy: policy, timeout: time.Second,
		lookup: func(_ context.Context, network, name string) ([]netip.Addr, error) {
			if name != host || network != "ip" {
				t.Error("lookup escaped the configured host")
			}
			if mixed.Load() {
				return []netip.Addr{addr, netip.MustParseAddr("192.0.2.9")}, nil
			}
			return []netip.Addr{addr}, nil
		},
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dials.Add(1)
			if address != endpoint.Host {
				t.Error("the dialer did not receive the checked numeric address")
			}
			return dialer.DialContext(ctx, network, address)
		},
	}
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.DialContext = guard.connect
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	target := "https://" + net.JoinHostPort(host, guard.port)
	for _, address := range []string{"foreign.example.com:" + guard.port, host + ":0"} {
		if _, err := guard.connect(t.Context(), "tcp", address); !errors.Is(err, ErrOutsidePolicy) {
			t.Fatal("dialer accepted a different host or port")
		}
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	transport.CloseIdleConnections()
	mixed.Store(true)
	if _, err := client.Do(request.Clone(t.Context())); !errors.Is(err, ErrOutsidePolicy) || dials.Load() != 1 || requests.Load() != 1 {
		t.Fatalf("mixed resolution was not rejected before opening a socket: %v", err)
	}
}

func TestEndpointDialerBoundsResolutionAndApprovedFallback(t *testing.T) {
	policy, err := Parse([]string{"127.0.0.0/24", "fd00::/64"})
	if err != nil {
		t.Fatal(err)
	}
	if !policy.allows(netip.MustParseAddr("::ffff:127.0.0.1")) || !policy.allows(netip.MustParseAddr("fd00::2")) ||
		policy.allows(netip.MustParseAddr("fd00::2%en0")) {
		t.Fatal("address-family normalization did not match the allowlist")
	}
	var routes []string
	guard := endpointDialer{host: "site.example", port: "443", policy: policy, timeout: time.Second,
		lookup: func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("fd00::2"), netip.MustParseAddr("127.0.0.1")}, nil
		},
		dial: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Error("approved dial had no deadline")
			}
			routes = append(routes, addr)
			if len(routes) == 1 {
				return nil, errors.New("first address unavailable")
			}
			left, right := net.Pipe()
			t.Cleanup(func() { _ = right.Close() })
			return left, nil
		},
	}
	conn, err := guard.connect(t.Context(), "tcp", "site.example:443")
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(routes, []string{"[fd00::2]:443", "127.0.0.1:443"}) {
		t.Fatal("fallback skipped or changed the approved addresses")
	}
	guard.lookup = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := guard.connect(ctx, "tcp", "site.example:443"); !errors.Is(err, context.Canceled) || len(routes) != 2 {
		t.Fatal("the canceled lookup reached TCP dial")
	}
}
