package discovery

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestDNSResolveNormalizesIPv4AndIPv6(t *testing.T) {
	d, err := NewDNS(DNSConfig{Scheme: "https", Port: 8443})
	if err != nil {
		t.Fatal(err)
	}
	d.lookup = func(ctx context.Context, network, name string) ([]netip.Addr, error) {
		if _, ok := ctx.Deadline(); !ok || network != "ip" || name != "api.internal." {
			t.Errorf("lookup(%q, %q) must use a bounded context", network, name)
		}
		return []netip.Addr{
			netip.MustParseAddr("2001:db8::2"),
			netip.MustParseAddr("192.0.2.2"),
			netip.MustParseAddr("::ffff:192.0.2.2"),
			netip.MustParseAddr("192.0.2.1"),
		}, nil
	}
	got, err := d.Resolve(t.Context(), "api.internal.")
	want := []string{"https://192.0.2.1:8443", "https://192.0.2.2:8443", "https://[2001:db8::2]:8443"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Resolve = %v, %v; want %v", got, err, want)
	}
}

func TestDNSRejectsInvalidConfiguration(t *testing.T) {
	for _, config := range []DNSConfig{
		{},
		{Port: 65536},
		{Port: 80, Scheme: "ftp"},
		{Port: 80, Timeout: -time.Second},
		{Port: 80, PollInterval: -time.Second},
	} {
		if _, err := NewDNS(config); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("NewDNS(%+v) = %v; want ErrInvalidConfig", config, err)
		}
	}
}

func TestDNSWatchKeepsPollingFromStartupThroughOutage(t *testing.T) {
	d, err := NewDNS(DNSConfig{Port: 8096, PollInterval: time.Millisecond, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()

	next := controlDNSLookup(d)
	updates, err := d.Watch(ctx, "api")
	if err != nil {
		t.Fatal(err)
	}

	temporary := &net.DNSError{IsTemporary: true}
	absent := &net.DNSError{IsNotFound: true}
	first := netip.MustParseAddr("192.0.2.1")
	second := netip.MustParseAddr("192.0.2.2")
	for _, step := range []struct {
		name    string
		result  dnsAnswer
		publish bool
		want    []string
	}{
		{name: "DNS unavailable at startup", result: dnsAnswer{err: temporary}},
		{name: "no replicas", result: dnsAnswer{err: absent}, publish: true},
		{name: "scale up", result: dnsAnswer{addresses: []netip.Addr{second, first}}, publish: true, want: []string{"http://192.0.2.1:8096", "http://192.0.2.2:8096"}},
		{name: "DNS rotates address order", result: dnsAnswer{addresses: []netip.Addr{first, second}}},
		{name: "DNS unavailable", result: dnsAnswer{err: temporary}},
		{name: "scale down", result: dnsAnswer{addresses: []netip.Addr{second}}, publish: true, want: []string{"http://192.0.2.2:8096"}},
		{name: "service disappears", result: dnsAnswer{err: absent}, publish: true},
		{name: "service reappears", result: dnsAnswer{addresses: []netip.Addr{first}}, publish: true, want: []string{"http://192.0.2.1:8096"}},
	} {
		select {
		case reply := <-next:
			// A new lookup starts only after the previous response is processed.
			select {
			case got := <-updates:
				t.Fatalf("%s: unexpected pending update %v", step.name, got)
			default:
			}
			reply <- step.result
		case <-ctx.Done():
			t.Fatalf("%s: missing lookup", step.name)
		}

		if step.publish {
			select {
			case got, ok := <-updates:
				if !ok || !slices.Equal(got, step.want) {
					t.Fatalf("%s: snapshot %v, open %v; want %v", step.name, got, ok, step.want)
				}
			case <-ctx.Done():
				t.Fatalf("%s: missing snapshot", step.name)
			}
		}
	}

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-updates:
		if ok {
			t.Fatal("Close published an unexpected snapshot")
		}
	case <-ctx.Done():
		t.Fatal("Close did not cancel the watch")
	}
	if _, err := d.Watch(t.Context(), "api"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Watch after Close = %v; want context.Canceled", err)
	}
}

type dnsAnswer struct {
	addresses []netip.Addr
	err       error
}

func controlDNSLookup(d *DNS) <-chan chan dnsAnswer {
	next := make(chan chan dnsAnswer)
	d.lookup = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		reply := make(chan dnsAnswer, 1)
		select {
		case next <- reply:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case result := <-reply:
			return result.addresses, result.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return next
}
