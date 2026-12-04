package siteendpoint

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

const maxNetworks = 32
const maxAddresses = 64

var errInvalidPolicy = errors.New("invalid site endpoint network policy")
var ErrOutsidePolicy = errors.New("site endpoint address is outside the approved networks")

type Policy []netip.Prefix

// Parse 区分未配置和空清单，并将等价的网段拼写转换为有序表示。
func Parse(values []string) (Policy, error) {
	if values == nil {
		return nil, nil
	}
	if len(values) == 0 || len(values) > maxNetworks {
		return nil, errInvalidPolicy
	}
	networks := make(Policy, 0, len(values))
	for _, value := range values {
		prefix, err := netip.ParsePrefix(value)
		if err != nil || prefix.Bits() == 0 || prefix.Addr().Is4In6() || prefix != prefix.Masked() {
			return nil, errInvalidPolicy
		}
		networks = append(networks, prefix)
	}
	slices.SortFunc(networks, func(a, b netip.Prefix) int {
		if order := a.Addr().Compare(b.Addr()); order != 0 {
			return order
		}
		return a.Bits() - b.Bits()
	})
	return slices.Compact(networks), nil
}

type dialContextFunc func(context.Context, string, string) (net.Conn, error)

type endpointDialer struct {
	policy     Policy
	host, port string
	literal    netip.Addr
	timeout    time.Duration
	lookup     func(context.Context, string, string) ([]netip.Addr, error)
	dial       dialContextFunc
}

// DialContext 固定后续连接的目标主机和端口，TLS 握手续用 HTTP 请求中的域名。
func (p Policy) DialContext(endpoint *url.URL, dialer *net.Dialer) (func(context.Context, string, string) (net.Conn, error), error) {
	if len(p) == 0 {
		return dialer.DialContext, nil
	}
	resolver := dialer.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	port := endpoint.Port()
	if port == "" {
		port = "443"
	}
	host := endpoint.Hostname()
	literal, _ := netip.ParseAddr(host)
	if literal.IsValid() && !p.allows(literal) {
		return nil, ErrOutsidePolicy
	}
	guard := endpointDialer{policy: slices.Clone(p), host: host, port: port, literal: literal,
		timeout: dialer.Timeout, lookup: resolver.LookupNetIP, dial: dialer.DialContext}
	return guard.connect, nil
}

func (p Policy) allows(address netip.Addr) bool {
	if !address.IsValid() || address.Zone() != "" {
		return false
	}
	address = address.Unmap()
	if address.IsUnspecified() || address.IsMulticast() {
		return false
	}
	for _, network := range p {
		if network.Contains(address) {
			return true
		}
	}
	return false
}

func (d endpointDialer) connect(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || !strings.EqualFold(host, d.host) || port != d.port || network != "tcp" {
		return nil, ErrOutsidePolicy
	}
	if d.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.timeout)
		defer cancel()
	}
	if d.literal.IsValid() {
		return d.dial(ctx, network, net.JoinHostPort(d.literal.Unmap().String(), port))
	}
	addresses, err := d.lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 || len(addresses) > maxAddresses {
		return nil, ErrOutsidePolicy
	}
	// 完整解析结果通过检查后，再使用数值地址拨号，避免第二次名称解析。
	for _, candidate := range addresses {
		if !d.policy.allows(candidate) {
			return nil, ErrOutsidePolicy
		}
	}
	return d.connectApproved(ctx, addresses)
}

func (d endpointDialer) connectApproved(ctx context.Context, addresses []netip.Addr) (net.Conn, error) {
	var last error
	for index, address := range addresses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		attempt, cancel := ctx, func() {}
		if deadline, ok := ctx.Deadline(); ok && index < len(addresses)-1 {
			share := time.Until(deadline) / time.Duration(len(addresses)-index)
			attempt, cancel = context.WithTimeout(ctx, max(250*time.Millisecond, share))
		}
		conn, err := d.dial(attempt, "tcp", net.JoinHostPort(address.Unmap().String(), d.port))
		cancel()
		if err == nil {
			return conn, nil
		}
		last = err
	}
	return nil, last
}
