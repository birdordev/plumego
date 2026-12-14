package delivery

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var errGatewayACME = errors.New("cannot verify the approved ACME configuration")

const (
	acmeHTTP01 = "http-01"
	acmeDNS01  = "dns-01"
)

type GatewayACMEProfile struct {
	Gateway               string              `json:"gateway_profile"`
	Domain                string              `json:"domain"`
	Version               string              `json:"version"`
	Directory             string              `json:"directory"`
	Email                 string              `json:"email"`
	AcceptTerms           bool                `json:"accept_terms"`
	AuthorityCA           string              `json:"authority_ca,omitempty"`
	Challenge             string              `json:"challenge,omitempty"`
	DNSProvider           string              `json:"dns_provider,omitempty"`
	DNSResolvers          []string            `json:"dns_resolvers,omitempty"`
	DNSPropagationSeconds int                 `json:"dns_propagation_seconds,omitempty"`
	RotateFrom            string              `json:"rotate_from_profile,omitempty"`
	Ingress               *GatewayACMEIngress `json:"tls_ingress,omitempty"`
}

type GatewayACMEIngress struct {
	IssuerSocket string `json:"issuer_socket"`
	StateDir     string `json:"state_directory"`
}

type GatewayACMEManifest struct {
	Domain                 string `json:"domain"`
	GatewayVersion         string `json:"gateway_version"`
	IssuerOrigin           string `json:"issuer_origin"`
	Challenge              string `json:"challenge"`
	DNSProvider            string `json:"dns_provider,omitempty"`
	CatalogGeneration      string `json:"catalog_generation,omitempty"`
	TLSIngress             bool   `json:"tls_ingress,omitempty"`
	PreviousAccountVersion string `json:"previous_account_version,omitempty"`
}

type GatewayACMEEvidence struct {
	LeafSHA   string    `json:"leaf_sha256"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (e GatewayACMEEvidence) Valid() bool {
	return hexDigestPattern.MatchString(e.LeafSHA) && validRecoveryProtectionDeadline(e.ExpiresAt)
}

type gatewayACME struct {
	profile  GatewayACMEProfile
	gateway  *Gateway
	site     gatewaySite
	manifest GatewayACMEManifest
	policy   []byte
	artifact string
	ingress  *gatewayACMEIngress
	rotation *gatewayACMERotation
}

type gatewayACMEIssuer struct {
	Module     string                `json:"module"`
	Directory  string                `json:"ca"`
	RetryCA    string                `json:"test_ca"`
	Email      string                `json:"email"`
	Timeout    time.Duration         `json:"acme_timeout"`
	Roots      []string              `json:"trusted_roots_pem_files,omitempty"`
	Challenges gatewayACMEChallenges `json:"challenges"`
}

type gatewayACMEChallenges struct {
	TLSALPN struct {
		Disabled bool `json:"disabled"`
	} `json:"tls-alpn"`
	HTTP *disabledACMEChallenge `json:"http,omitempty"`
	DNS  *gatewayACMEDNS        `json:"dns,omitempty"`
}

type disabledACMEChallenge struct {
	Disabled bool `json:"disabled"`
}

func ParseGatewayACMEManifest(raw string) (GatewayACMEManifest, error) {
	var m GatewayACMEManifest
	if len(raw) > 2048 || decodeSiteJSON([]byte(raw), &m) != nil || !m.valid() ||
		m.CatalogGeneration != "" && !hexDigestPattern.MatchString(m.CatalogGeneration) {
		return m, errGatewayACME
	}
	body, err := json.Marshal(m)
	if err != nil || raw != string(body) {
		return m, errGatewayACME
	}
	return m, nil
}

func (m GatewayACMEManifest) valid() bool {
	origin, err := acmeDirectoryURL(m.IssuerOrigin)
	return err == nil && m.IssuerOrigin == "https://"+origin.Host && validDomain(m.Domain) &&
		versionPattern.MatchString(m.GatewayVersion) &&
		(m.PreviousAccountVersion == "" || m.TLSIngress && versionPattern.MatchString(m.PreviousAccountVersion)) && validACMEChallenge(m.Challenge, m.DNSProvider)
}

func validACMEChallenge(challenge, provider string) bool {
	return challenge == acmeHTTP01 && provider == "" || challenge == acmeDNS01 && namePattern.MatchString(provider)
}

func GatewayACMEFingerprint(gateway, version, artifact, baseline, manifest string) string {
	// 保留既有签名域。清单中的验证方式和 DNS 模块名也参与签名。
	return sum([]byte(strings.Join([]string{"site-acme-http-01-v1", gateway, version, artifact, baseline, manifest}, "\x00")))
}

func acmeDirectoryURL(value string) (*url.URL, error) {
	if len(value) > 1024 || strings.ContainsAny(value, "{}?#\r\n\t ") {
		return nil, errGatewayACME
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errGatewayACME
	}
	host := u.Hostname()
	if host != "localhost" && net.ParseIP(host) == nil && !validDomain(strings.ToLower(host)) {
		return nil, errGatewayACME
	}
	if port := u.Port(); port != "" {
		if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
			return nil, errGatewayACME
		}
	}
	return u, nil
}

func loadGatewayACME(path string) (gatewayACME, error) {
	var p GatewayACMEProfile
	if err := DecodeFile(path, &p); err != nil {
		return gatewayACME{}, errGatewayACME
	}
	return loadGatewayACMEProfile(p)
}

func loadGatewayACMEProfile(p GatewayACMEProfile) (gatewayACME, error) {
	a, err := buildGatewayACMEProfile(p)
	if err != nil || p.RotateFrom == "" {
		return a, err
	}
	return a.withAccountRotation(p.RotateFrom)
}

func buildGatewayACMEProfile(p GatewayACMEProfile) (gatewayACME, error) {
	var acme gatewayACME
	if !safeAbsolute(p.Gateway) || !validDomain(p.Domain) ||
		!versionPattern.MatchString(p.Version) || !p.AcceptTerms {
		return acme, errGatewayACME
	}
	if p.Challenge == "" {
		p.Challenge = acmeHTTP01
	}
	if !validACMEChallenge(p.Challenge, p.DNSProvider) || !p.validDNSSettings() {
		return acme, errGatewayACME
	}
	u, err := acmeDirectoryURL(p.Directory)
	address, emailErr := mail.ParseAddress(p.Email)
	if err != nil || u.Path == "" || emailErr != nil || address.Address != p.Email || len(p.Email) > 254 || strings.ContainsAny(p.Email, "{}") {
		return acme, errGatewayACME
	}
	g, err := LoadGateway(p.Gateway)
	if err != nil || g.profile.Lifecycle != "" || (g.profile.TLSIngress != nil) != (p.Ingress != nil) {
		return acme, errGatewayACME
	}
	for _, site := range g.sites {
		if site.domain == p.Domain {
			return newGatewayACME(p, g, site, "https://"+u.Host)
		}
	}
	return acme, errGatewayACME
}

func newGatewayACME(p GatewayACMEProfile, g *Gateway, site gatewaySite, origin string) (gatewayACME, error) {
	issuer := gatewayACMEIssuer{Module: "acme", Directory: p.Directory, RetryCA: p.Directory, Email: p.Email, Timeout: 45 * time.Second}
	issuer.Challenges.TLSALPN.Disabled = true
	if p.Challenge == acmeDNS01 {
		issuer.Challenges.HTTP = &disabledACMEChallenge{Disabled: true}
		issuer.Challenges.DNS = &gatewayACMEDNS{PropagationTimeout: p.dnsPropagation(), Resolvers: p.DNSResolvers}
		issuer.Timeout = p.dnsPropagation() + time.Minute
	}
	var authorityHash string
	if p.AuthorityCA != "" {
		pem, err := readPrivate(p.AuthorityCA, gatewayCertificateLimit)
		if err != nil || !x509.NewCertPool().AppendCertsFromPEM(pem) {
			return gatewayACME{}, errGatewayACME
		}
		issuer.Roots = []string{p.AuthorityCA}
		authorityHash = sum(pem)
	}
	source := struct {
		Subjects []string            `json:"subjects"`
		Issuers  []gatewayACMEIssuer `json:"issuers"`
		Storage  map[string]string   `json:"storage,omitempty"`
	}{Subjects: []string{p.Domain}, Issuers: []gatewayACMEIssuer{issuer}}
	var ingress *gatewayACMEIngress
	if p.Ingress != nil {
		base, err := json.Marshal(source)
		if err != nil {
			return gatewayACME{}, err
		}
		ingress, err = newGatewayACMEIngress(p, g, sum(base), authorityHash)
		if err != nil {
			return gatewayACME{}, err
		}
		source.Storage = map[string]string{"module": "file_system", "root": ingress.cache}
	}
	policy, err := json.Marshal(source)
	if err != nil {
		return gatewayACME{}, errGatewayACME
	}
	policy, err = canonicalCertificateConfig(policy)
	if err != nil {
		return gatewayACME{}, err
	}
	manifest := GatewayACMEManifest{Domain: p.Domain, GatewayVersion: g.profile.Version, IssuerOrigin: origin,
		Challenge: p.Challenge, DNSProvider: p.DNSProvider, TLSIngress: ingress != nil}
	parts := []string{g.fingerprint("").ArtifactSHA256, sum(policy), authorityHash}
	if p.Challenge == acmeDNS01 {
		parts = append(parts, p.DNSProvider)
	}
	artifact := sum([]byte(strings.Join(parts, "\x00")))
	return gatewayACME{profile: p, gateway: g, site: site, manifest: manifest, policy: policy, artifact: artifact, ingress: ingress}, nil
}
