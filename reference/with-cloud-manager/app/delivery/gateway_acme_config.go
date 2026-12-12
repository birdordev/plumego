package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"
)

type caddyGatewayHTTP struct {
	HTTPPort int                           `json:"http_port"`
	Servers  map[string]caddyGatewayServer `json:"servers"`
}

type caddyGatewayServer struct {
	TrustedUnix bool              `json:"trusted_proxies_unix"`
	ClientIP    []string          `json:"client_ip_headers"`
	Listen      []string          `json:"listen"`
	Routes      []gatewayRoute    `json:"routes"`
	Policies    []json.RawMessage `json:"tls_connection_policies"`
	AutoHTTPS   struct {
		Disabled             bool     `json:"disable"`
		CertificatesDisabled bool     `json:"disable_certificates"`
		Skip                 []string `json:"skip"`
		SkipCertificates     []string `json:"skip_certificates"`
	} `json:"automatic_https"`
}

type gatewayACMEConfig struct {
	body      []byte
	etag      string
	apps      map[string]json.RawMessage
	tls       map[string]json.RawMessage
	automate  map[string]json.RawMessage
	loaders   map[string]json.RawMessage
	policies  []json.RawMessage
	domains   []string
	installed bool
}

func (a gatewayACME) readConfig(ctx context.Context) (gatewayACMEConfig, error) {
	var cfg gatewayACMEConfig
	var err error
	cfg.body, cfg.etag, err = a.issuerGateway().readCaddyApps(ctx)
	if err != nil {
		return cfg, err
	}
	var app caddyGatewayHTTP
	if json.Unmarshal(cfg.body, &cfg.apps) != nil || cfg.apps == nil ||
		(cfg.apps["http"] != nil && json.Unmarshal(cfg.apps["http"], &app) != nil) || !a.validHTTP(app) ||
		decodeACMEObject(cfg.apps["tls"], &cfg.tls) != nil || decodeACMEObject(cfg.tls["automation"], &cfg.automate) != nil ||
		decodeACMEObject(cfg.tls["certificates"], &cfg.loaders) != nil {
		return cfg, errGatewayACME
	}
	if a.profile.Challenge == acmeDNS01 && !a.checkDNSProvider(cfg.tls["dns"]) {
		return cfg, &OperationPhaseError{Phase: "acme_dns_provider", Err: errGatewayACME}
	}
	if raw := cfg.automate["policies"]; raw != nil && json.Unmarshal(raw, &cfg.policies) != nil {
		return cfg, errGatewayACME
	}
	if raw := cfg.loaders["automate"]; raw != nil && json.Unmarshal(raw, &cfg.domains) != nil {
		return cfg, errGatewayACME
	}
	if len(cfg.policies) > 64 || len(cfg.domains) > 64 || !a.unmanagedLoaders(cfg.loaders) {
		return cfg, errGatewayACME
	}
	for _, managed := range cfg.domains {
		name, wildcard := strings.CutPrefix(managed, "*.")
		if !validDomain(name) || wildcard && strings.HasSuffix(a.site.domain, "."+name) {
			return cfg, errGatewayACME
		}
	}
	position := slices.Index(cfg.domains, a.site.domain)
	foundPolicy, err := a.selectedPolicy(cfg.policies)
	if err != nil || foundPolicy != (position >= 0) || position >= 0 && slices.Contains(cfg.domains[position+1:], a.site.domain) {
		return cfg, errGatewayACME
	}
	cfg.installed = foundPolicy
	return cfg, nil
}

func decodeACMEObject(raw json.RawMessage, target *map[string]json.RawMessage) error {
	if raw == nil {
		*target = make(map[string]json.RawMessage)
		return nil
	}
	if json.Unmarshal(raw, target) != nil || *target == nil {
		return errGatewayACME
	}
	return nil
}

func (a gatewayACME) validHTTP(app caddyGatewayHTTP) bool {
	if a.ingress != nil {
		return a.validIngressIssuerHTTP(app)
	}
	srv, ok := app.Servers[a.gateway.profile.Name]
	if !ok || !listensOnPort(srv.Listen, a.gateway.profile.TLSPort) || !acmeTLSSelection(srv.Policies, a.site.domain) {
		return false
	}
	routes, err := json.Marshal(srv.Routes)
	if err != nil || !bytes.Equal(routes, a.gateway.routes) {
		return false
	}
	auto := srv.AutoHTTPS
	if !auto.Disabled && !auto.CertificatesDisabled && !slices.Contains(auto.Skip, a.site.domain) && !slices.Contains(auto.SkipCertificates, a.site.domain) {
		return false
	}
	if a.profile.Challenge == acmeDNS01 {
		return true
	}
	port := app.HTTPPort
	if port == 0 {
		port = 80
	}
	if port < 1 || port > 65535 || port == a.gateway.profile.TLSPort {
		return false
	}
	for _, listener := range app.Servers {
		if len(listener.Policies) == 0 && listensOnPort(listener.Listen, port) {
			return true
		}
	}
	return false
}

func listensOnPort(listeners []string, port int) bool {
	wanted := strconv.Itoa(port)
	for _, listener := range listeners {
		_, actual, err := net.SplitHostPort(listener)
		if err == nil && actual == wanted {
			return true
		}
	}
	return false
}

func acmeTLSSelection(policies []json.RawMessage, domain string) bool {
	for _, raw := range policies {
		if bytes.Equal(raw, []byte("{}")) {
			return true
		}
		var fields map[string]json.RawMessage
		var match map[string][]string
		if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(fields["match"], &match) != nil || len(match) != 1 || len(match["sni"]) == 0 {
			return false
		}
		for _, name := range match["sni"] {
			if !validDomain(name) {
				return false
			}
		}
		if slices.Contains(match["sni"], domain) {
			return len(fields) == 1
		}
	}
	return false
}

func (a gatewayACME) unmanagedLoaders(loaders map[string]json.RawMessage) bool {
	for name, raw := range loaders {
		switch name {
		case "automate":
		case "load_files":
			var files []caddyCertificateFile
			if json.Unmarshal(raw, &files) != nil {
				return false
			}
			for _, file := range files {
				if len(file.Tags) != 1 {
					return false
				}
				name, ok := strings.CutPrefix(file.Tags[0], "plumego-cert-")
				if !ok || !validDomain(name) || name == a.site.domain {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func (a gatewayACME) selectedPolicy(policies []json.RawMessage) (bool, error) {
	installed := false
	fallback := false
	for _, raw := range policies {
		var policy struct {
			Subjects []string `json:"subjects"`
		}
		if json.Unmarshal(raw, &policy) != nil {
			return false, errGatewayACME
		}
		if len(policy.Subjects) == 0 {
			fallback = true
		}
		for _, subject := range policy.Subjects {
			name, wild := strings.CutPrefix(subject, "*.")
			if !validDomain(name) || wild && strings.HasSuffix(a.site.domain, "."+name) {
				return false, errGatewayACME
			}
			if name == a.site.domain && !wild {
				if installed || fallback || !bytes.Equal(raw, a.policy) {
					return false, errGatewayACME
				}
				installed = true
			}
		}
	}
	return installed, nil
}

func (a gatewayACME) install(cfg gatewayACMEConfig) ([]byte, error) {
	if len(cfg.policies) >= 64 || len(cfg.domains) >= 64 {
		return nil, errGatewayACME
	}
	var err error
	policies := append([]json.RawMessage{a.policy}, cfg.policies...)
	domains := append(slices.Clone(cfg.domains), a.site.domain)
	if cfg.automate["policies"], err = json.Marshal(policies); err != nil {
		return nil, errGatewayACME
	}
	if cfg.loaders["automate"], err = json.Marshal(domains); err != nil {
		return nil, errGatewayACME
	}
	if cfg.tls["automation"], err = json.Marshal(cfg.automate); err != nil {
		return nil, errGatewayACME
	}
	if cfg.tls["certificates"], err = json.Marshal(cfg.loaders); err != nil {
		return nil, errGatewayACME
	}
	if cfg.apps["tls"], err = json.Marshal(cfg.tls); err != nil {
		return nil, errGatewayACME
	}
	body, err := json.Marshal(cfg.apps)
	if err != nil {
		return nil, errGatewayACME
	}
	return canonicalCertificateConfig(body)
}
