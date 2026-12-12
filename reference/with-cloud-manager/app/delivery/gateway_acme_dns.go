package delivery

import (
	"encoding/json"
	"net/netip"
	"slices"
	"time"
)

type gatewayACMEDNS struct {
	PropagationTimeout time.Duration `json:"propagation_timeout"`
	Resolvers          []string      `json:"resolvers,omitempty"`
}

func (p GatewayACMEProfile) validDNSSettings() bool {
	if p.Challenge != acmeDNS01 {
		return len(p.DNSResolvers) == 0 && p.DNSPropagationSeconds == 0
	}
	if len(p.DNSResolvers) > 4 || p.DNSPropagationSeconds != 0 && (p.DNSPropagationSeconds < 10 || p.DNSPropagationSeconds > 300) {
		return false
	}
	for i, resolver := range p.DNSResolvers {
		if !validACMEResolver(resolver) || slices.Contains(p.DNSResolvers[:i], resolver) {
			return false
		}
	}
	return true
}

func validACMEResolver(resolver string) bool {
	if a, err := netip.ParseAddr(resolver); err == nil {
		return a.Zone() == "" && !a.IsUnspecified() && !a.IsMulticast()
	}
	a, err := netip.ParseAddrPort(resolver)
	return err == nil && a.Port() > 0 && a.Addr().Zone() == "" && !a.Addr().IsUnspecified() && !a.Addr().IsMulticast()
}

func (p GatewayACMEProfile) dnsPropagation() time.Duration {
	if p.DNSPropagationSeconds == 0 {
		return 2 * time.Minute
	}
	return time.Duration(p.DNSPropagationSeconds) * time.Second
}

func (a gatewayACME) checkDNSProvider(raw json.RawMessage) bool {
	var provider struct {
		Name string `json:"name"`
	}
	return json.Unmarshal(raw, &provider) == nil && provider.Name == a.profile.DNSProvider
}
