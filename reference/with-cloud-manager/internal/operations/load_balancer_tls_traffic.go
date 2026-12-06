package operations

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
)

type LoadBalancerTLSTrafficPlan struct {
	Endpoint       netip.AddrPort             `json:"endpoint"`
	ServerName     string                     `json:"server_name"`
	LeafSPKISHA256 string                     `json:"leaf_spki_sha256"`
	Versions       []string                   `json:"versions"`
	HTTPS          *LoadBalancerTLSHTTPSCheck `json:"https,omitempty"`
}

type LoadBalancerTLSHTTPSCheck struct {
	Path       string `json:"path"`
	Status     int    `json:"status"`
	BodySHA256 string `json:"body_sha256"`
}

type LoadBalancerTLSTrafficReport struct {
	Plan    LoadBalancerTLSTrafficPlan     `json:"plan"`
	Samples []LoadBalancerTLSTrafficSample `json:"samples"`
}

type LoadBalancerTLSTrafficSample struct {
	Version        string `json:"version"`
	CipherSuite    uint16 `json:"cipher_suite"`
	LeafSPKISHA256 string `json:"leaf_spki_sha256"`
	HTTPStatus     int    `json:"http_status,omitempty"`
	HTTPBodySHA256 string `json:"http_body_sha256,omitempty"`
}

var tlsTrafficPath = regexp.MustCompile(`^/[a-zA-Z0-9._~/\-]{0,255}$`)

func LoadBalancerTLSVersion(name string) uint16 {
	switch name {
	case "TLS1.2":
		return tls.VersionTLS12
	case "TLS1.3":
		return tls.VersionTLS13
	default:
		return 0
	}
}

func (p LoadBalancerTLSTrafficPlan) Valid() bool {
	ip := p.Endpoint.Addr()
	if p.Endpoint.Port() == 0 || (!ip.IsGlobalUnicast() && !ip.IsLoopback()) || ip.Zone() != "" || ip.Is4In6() ||
		!provider.ValidWorkloadName(p.ServerName) || !validTrafficDigest(p.LeafSPKISHA256) ||
		len(p.Versions) == 0 || len(p.Versions) > 2 || !slices.IsSorted(p.Versions) {
		return false
	}
	if _, err := netip.ParseAddr(p.ServerName); err == nil {
		return false
	}
	for index, name := range p.Versions {
		if LoadBalancerTLSVersion(name) == 0 || (index != 0 && name == p.Versions[index-1]) {
			return false
		}
	}
	return p.HTTPS == nil || p.HTTPS.valid()
}

func (p LoadBalancerTLSHTTPSCheck) valid() bool {
	return tlsTrafficPath.MatchString(p.Path) && (p.Path == "/" || path.Clean(p.Path) == strings.TrimSuffix(p.Path, "/")) &&
		p.Status >= 200 && p.Status <= 299 && validTrafficDigest(p.BodySHA256)
}

func validTrafficDigest(value string) bool {
	if len(value) != sha256.Size*2 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (r LoadBalancerTLSTrafficReport) Matches(expected LoadBalancerTLSTrafficPlan) bool {
	plan := r.Plan
	if !plan.Valid() || plan.Endpoint != expected.Endpoint || plan.ServerName != expected.ServerName || plan.LeafSPKISHA256 != expected.LeafSPKISHA256 ||
		!slices.Equal(plan.Versions, expected.Versions) || (plan.HTTPS == nil) != (expected.HTTPS == nil) ||
		(plan.HTTPS != nil && *plan.HTTPS != *expected.HTTPS) || len(r.Samples) != len(plan.Versions) {
		return false
	}
	for index, sample := range r.Samples {
		if sample.Version != plan.Versions[index] || sample.LeafSPKISHA256 != plan.LeafSPKISHA256 || !sample.validCipher() || !sample.matchesHTTPS(plan.HTTPS) {
			return false
		}
	}
	return true
}

func (s LoadBalancerTLSTrafficSample) validCipher() bool {
	for _, suite := range tls.CipherSuites() {
		if suite.ID == s.CipherSuite {
			return slices.Contains(suite.SupportedVersions, LoadBalancerTLSVersion(s.Version))
		}
	}
	return false
}

func (s LoadBalancerTLSTrafficSample) matchesHTTPS(expected *LoadBalancerTLSHTTPSCheck) bool {
	if expected == nil {
		return s.HTTPStatus == 0 && s.HTTPBodySHA256 == ""
	}
	return s.HTTPStatus == expected.Status && s.HTTPBodySHA256 == expected.BodySHA256
}
