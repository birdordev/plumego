package delivery

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type GatewayProfile struct {
	Name          string               `json:"name"`
	Version       string               `json:"version"`
	AdminSocket   string               `json:"admin_socket"`
	TLSPort       int                  `json:"tls_port"`
	RootCA        string               `json:"root_ca,omitempty"`
	TLSIngress    *GatewayTLSIngress   `json:"tls_ingress,omitempty"`
	Sites         []SiteBinding        `json:"sites"`
	Lifecycle     string               `json:"lifecycle,omitempty"`
	RetireDomains []string             `json:"retire_domains,omitempty"`
	Retirement    *GatewayRetirement   `json:"retirement,omitempty"`
	AccessPolicy  *GatewayAccessPolicy `json:"access_policy,omitempty"`
}

var errGatewayLifecycle = errors.New("gateway lifecycle request would change an unrelated route")

type SiteBinding struct {
	Domain        string                   `json:"domain"`
	Bundle        string                   `json:"bundle,omitempty"`
	NativeProject *GatewayProjectBinding   `json:"native_project,omitempty"`
	NativeLNMP    *NativeLNMPReleaseBundle `json:"native_lnmp,omitempty"`
	AccessPolicy  *GatewayAccessPolicy     `json:"access_policy,omitempty"`
}

type GatewayIntent struct {
	Manifest             string
	Name                 string
	Version              string
	Lifecycle            string
	ArtifactSHA256       string
	BaselineSHA256       string
	ProjectOriginsSHA256 string
	SHA256               string
}

type Gateway struct {
	retirementManifest          string
	retirementCatalogGeneration string
	profile                     GatewayProfile
	socket                      os.FileInfo
	routes                      []byte
	sites                       []gatewaySite
	client                      *http.Client
	ca                          *x509.CertPool
	caHash                      string
	retiring                    ComposeBundle
	retiringNative              *gatewayNativeLNMP
	retiringHost                string
}

type gatewaySite struct {
	domain  string
	bundle  ComposeBundle
	native  *gatewayNativeLNMP
	project *gatewayProject
}

type gatewayRoute struct {
	ID       string                `json:"@id"`
	Match    []map[string][]string `json:"match"`
	Handle   []map[string]any      `json:"handle"`
	Terminal bool                  `json:"terminal"`
}

func (p GatewayProfile) validate() error {
	if !namePattern.MatchString(p.Name) || !versionPattern.MatchString(p.Version) || !safeAbsolute(p.AdminSocket) ||
		p.TLSPort < 1 || p.TLSPort > 65535 || p.Sites == nil || len(p.Sites) > 24 ||
		(p.RootCA != "" && !safeAbsolute(p.RootCA)) || !p.validLifecycle() ||
		(p.TLSIngress != nil && (!p.TLSIngress.valid() || p.TLSIngress.BackendSocket == p.AdminSocket)) {
		return errors.New("invalid gateway profile")
	}
	if err := p.AccessPolicy.validate(p.TLSIngress != nil); err != nil {
		return err
	}
	for _, site := range p.Sites {
		origins := 0
		if site.Bundle != "" {
			origins++
		}
		if site.NativeLNMP != nil {
			origins++
		}
		if site.NativeProject != nil {
			origins++
			if p.Lifecycle != "" || p.Retirement != nil {
				return errors.New("native project origins require a managed gateway release profile")
			}
		}
		if origins != 1 {
			return errors.New("site domain requires one gateway origin")
		}
		if err := site.AccessPolicy.validate(p.TLSIngress != nil); err != nil {
			return err
		}
	}
	return nil
}

func GatewayBootstrap(path string) ([]byte, error) {
	var p GatewayProfile
	if err := DecodeFile(path, &p); err != nil {
		return nil, err
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	server := map[string]any{"listen": []string{":" + strconv.Itoa(p.TLSPort)}, "routes": []gatewayRoute{}}
	if p.TLSIngress != nil {
		server["listen"] = []string{p.TLSIngress.listenBackend()}
		server["automatic_https"] = map[string]bool{"disable": true}
		server["trusted_proxies_unix"] = true
	}
	return json.MarshalIndent(map[string]any{
		"admin": map[string]string{"listen": "unix/" + p.AdminSocket},
		"apps": map[string]any{"http": map[string]any{"servers": map[string]any{
			p.Name: server,
		}}},
	}, "", "  ")
}

func LoadGateway(path string) (*Gateway, error) {
	var p GatewayProfile
	if err := DecodeFile(path, &p); err != nil {
		return nil, err
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	if err := privateDirectory(filepath.Dir(p.AdminSocket)); err != nil {
		return nil, err
	}
	socket, err := os.Lstat(p.AdminSocket)
	if err != nil || socket.Mode()&os.ModeSocket == 0 || socket.Mode().Perm()&0007 != 0 {
		return nil, errors.New("protected Caddy administration socket required")
	}
	ca, caHash, err := loadGatewayTrust(p.RootCA)
	if err != nil {
		return nil, err
	}
	g := &Gateway{profile: p, socket: socket, ca: ca, caHash: caHash}
	sort.Slice(p.Sites, func(i, j int) bool { return p.Sites[i].Domain < p.Sites[j].Domain })
	sort.Strings(p.RetireDomains)
	routes := make([]gatewayRoute, 0, len(p.Sites))
	seen := map[string]bool{}
	for _, site := range p.Sites {
		if !validDomain(site.Domain) || seen[site.Domain] {
			return nil, errors.New("invalid or duplicate site domain")
		}
		seen[site.Domain] = true
		origin, err := loadGatewaySite(site)
		if err != nil {
			return nil, err
		}
		for _, existing := range g.sites {
			if origin.conflicts(existing) {
				return nil, errors.New("managed origin conflicts with another gateway site")
			}
		}
		g.sites = append(g.sites, origin)
		handlers, err := gatewaySiteHandlers(origin, p.AccessPolicy, site.AccessPolicy)
		if err != nil {
			return nil, err
		}
		routes = append(routes, gatewayRoute{ID: g.routePrefix() + site.Domain, Terminal: true,
			Match:  []map[string][]string{{"host": {site.Domain}}},
			Handle: handlers,
		})
	}
	if p.Retirement != nil {
		if err := g.loadRetirement(); err != nil {
			return nil, err
		}
		g.retirementManifest, err = g.describeRetirement(nil, "")
		if err != nil {
			return nil, err
		}
	}
	data, err := json.Marshal(routes)
	if err != nil {
		return nil, err
	}
	if len(data) > 128<<10 {
		return nil, errors.New("gateway route collection exceeds bounds")
	}
	g.routes = data
	g.client = protectedCaddyClient(p.AdminSocket, socket)
	return g, nil
}

func protectedCaddyClient(path string, socket os.FileInfo) *http.Client {
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		now, err := os.Lstat(path)
		if err != nil || !os.SameFile(socket, now) || now.Mode().Perm()&0007 != 0 {
			return nil, errors.New("gateway socket identity changed")
		}
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", path)
	}}
	return &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: noRedirect}
}

func loadGatewayTrust(path string) (*x509.CertPool, string, error) {
	if path == "" {
		return nil, "", nil
	}
	pem, err := readPrivate(path, 64<<10)
	if err != nil {
		return nil, "", err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, "", errors.New("invalid site trust bundle")
	}
	return pool, sum(pem), nil
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (g *Gateway) Identity() (name, version string) {
	return g.profile.Name, g.profile.Version
}

func (g *Gateway) routePrefix() string { return "plumego-site-" + g.profile.Name + "-" }

func (g *Gateway) nativePath() string {
	return "/config/apps/http/servers/" + g.profile.Name + "/routes"
}

func (g *Gateway) fingerprint(baseline string) GatewayIntent {
	values := []string{g.profile.Name, g.profile.Version, g.profile.AdminSocket, strconv.Itoa(g.profile.TLSPort), g.caHash, sum(g.routes)}
	if g.profile.TLSIngress != nil {
		values = append(values, g.profile.tlsIngressScope())
	}
	for _, site := range g.sites {
		values = site.appendFingerprint(values)
	}
	if g.profile.Lifecycle != "" {
		values = append(values, g.profile.Lifecycle, strings.Join(g.profile.RetireDomains, ","))
	}
	if r := g.profile.Retirement; r != nil {
		if g.retiringNative != nil {
			release := g.retiringNative.bundle
			values = append(values, "retirement-native-lnmp-v1", r.Repository, r.RecoveryPoint, r.RecoverySHA256,
				release.Profile, release.Bundle, release.SHA256, g.retiringHost)
			if r.ReclaimDirectory != "" {
				values = append(values, "native-reclaim", r.ReclaimDirectory)
			}
		} else {
			values = append(values, "retirement-v1", r.Repository, r.RecoveryPoint, r.RecoverySHA256, r.Bundle,
				g.retiring.SHA256, g.retiring.Target.EngineID, strconv.Itoa(g.retiring.Target.Port), r.StopSHA256, r.StopArtifactSHA256)
		}
		if r.ReclaimRuntime {
			values = append(values, "reclaim-runtime")
		}
	}
	manifest := g.retirementManifest
	if manifest != "" {
		values = append(values, "retirement-protection", manifest)
	}
	artifact := sum([]byte(strings.Join(values, "\x00")))
	fingerprint := GatewayReleaseIntentFingerprint(artifact, baseline)
	if manifest != "" {
		fingerprint = GatewayRetirementFingerprint(g.profile.Name, g.profile.Version, artifact, baseline, manifest)
	}
	return GatewayIntent{Name: g.profile.Name, Version: g.profile.Version, Lifecycle: g.profile.Lifecycle, ArtifactSHA256: artifact,
		BaselineSHA256: baseline, SHA256: fingerprint, Manifest: manifest}
}

func (g *Gateway) Plan(ctx context.Context) (GatewayIntent, error) {
	intent, _, err := g.plan(ctx, nil)
	return intent, err
}

func (g *Gateway) plan(ctx context.Context, inspect func([]byte) error) (_ GatewayIntent, _ []GatewayProjectOrigin, retErr error) {
	if g.retiringNative != nil {
		intent, err := g.planNativeRetirement(ctx)
		return intent, nil, err
	}
	if r := g.profile.Retirement; r != nil {
		if r.ProtectUntil != nil && !r.ProtectUntil.After(time.Now()) {
			return GatewayIntent{}, nil, errGatewayRetirement
		}
		repo, _, err := g.lockRetirement(ctx)
		if err != nil {
			return GatewayIntent{}, nil, err
		}
		defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	}
	current, etag, err := g.current(ctx)
	if err != nil {
		return GatewayIntent{}, nil, err
	}
	if !g.allowsLifecycle(current) && (g.profile.Retirement == nil || !bytes.Equal(current, g.routes)) {
		return GatewayIntent{}, nil, errGatewayLifecycle
	}
	guard, err := g.verifyNativeOrigins(ctx, nil)
	if err != nil {
		return GatewayIntent{}, nil, err
	}
	defer func() { retErr = errors.Join(retErr, guard.close()) }()
	if inspect != nil {
		if err := inspect(current); err != nil {
			return GatewayIntent{}, nil, err
		}
	}
	projectGuard, err := g.lockProjectOrigins(ctx)
	if err != nil {
		return GatewayIntent{}, nil, err
	}
	defer func() { retErr = errors.Join(retErr, projectGuard.close()) }()
	origins, err := g.projectOrigins(ctx, true)
	if err != nil {
		return GatewayIntent{}, nil, err
	}
	return g.withProjectOrigins(sum([]byte(etag)), GatewayProjectOriginsSHA(origins)), origins, nil
}

func (g *Gateway) Execute(ctx context.Context, approved GatewayIntent, execute bool, authorize func(context.Context) error) (bool, bool, error) {
	if g.profile.Retirement != nil {
		return false, false, errGatewayRetirement
	}
	return g.applyRoutes(ctx, approved, execute, authorize)
}

func (g *Gateway) applyRoutes(ctx context.Context, approved GatewayIntent, execute bool, authorize func(context.Context) error) (bool, bool, error) {
	return g.applyRoutesWithUnits(ctx, approved, execute, authorize, nil, nil)
}

func (g *Gateway) applyRoutesWithUnits(ctx context.Context, approved GatewayIntent, execute bool, authorize func(context.Context) error, units *os.Root, record gatewayRollbackRecorder) (_ bool, _ bool, retErr error) {
	if g.withProjectOrigins(approved.BaselineSHA256, approved.ProjectOriginsSHA256) != approved {
		return false, false, errors.New("gateway plan differs from approval")
	}
	current, etag, err := g.current(ctx)
	if err != nil {
		return false, false, err
	}
	guard, err := g.verifyNativeOrigins(ctx, units)
	if err != nil {
		return false, false, err
	}
	defer func() { retErr = errors.Join(retErr, guard.close()) }()
	projectGuard, err := g.lockProjectOrigins(ctx)
	if err != nil {
		return false, false, err
	}
	defer func() { retErr = errors.Join(retErr, projectGuard.close()) }()
	if err := g.confirmProjectOrigins(ctx, approved.ProjectOriginsSHA256, false); err != nil {
		return false, false, err
	}
	if bytes.Equal(current, g.routes) {
		_, err := g.CheckTLS(ctx, 0)
		return err == nil, execute && err != nil, err
	}
	if !execute || sum([]byte(etag)) != approved.BaselineSHA256 || !g.allowsLifecycle(current) {
		return false, false, errors.New("gateway route revision differs from approval")
	}
	for _, site := range g.sites {
		if site.native == nil && site.project == nil {
			if err := site.checkOrigin(ctx); err != nil {
				return false, false, err
			}
		}
	}
	if authorize == nil {
		return false, false, errors.New("gateway write authorization is required")
	}
	if err := authorize(ctx); err != nil {
		return false, false, &OperationPhaseError{Phase: "authorization", Err: err}
	}
	if approved.ProjectOriginsSHA256 != "" {
		if err := g.confirmProjectOrigins(ctx, approved.ProjectOriginsSHA256, true); err != nil {
			return false, false, err
		}
	}
	_, _, err = g.request(ctx, http.MethodPatch, etag, g.routes)
	// HTTP 响应丢失时，按路由和 HTTPS 状态只读确认。
	active, activeETag, observed := g.current(ctx)
	if observed != nil || !bytes.Equal(active, g.routes) {
		return false, true, errors.Join(errors.New("gateway routes could not be confirmed"), err, observed)
	}
	_, healthErr := g.CheckTLS(ctx, 0)
	if approved.ProjectOriginsSHA256 != "" {
		healthErr = errors.Join(healthErr, g.confirmProjectOrigins(ctx, approved.ProjectOriginsSHA256, false))
		if healthErr != nil {
			return false, true, g.revertProjectCutover(ctx, current, activeETag, errors.Join(err, healthErr), record)
		}
	}
	return healthErr == nil, true, errors.Join(err, healthErr)
}

func (g *Gateway) current(ctx context.Context) ([]byte, string, error) {
	data, etag, err := g.request(ctx, http.MethodGet, "", nil)
	if err != nil || len(etag) > 512 || !strings.HasPrefix(etag, `"`+g.nativePath()+" ") || !strings.HasSuffix(etag, `"`) {
		return nil, "", errors.New("gateway did not supply a scoped route revision")
	}
	var routes []gatewayRoute
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&routes) != nil || d.Decode(new(any)) != io.EOF || routes == nil {
		return nil, "", errors.New("unexpected gateway route collection")
	}
	for _, route := range routes {
		if !strings.HasPrefix(route.ID, g.routePrefix()) && g.profile.Lifecycle != "adopt" {
			return nil, "", errors.New("gateway includes unmanaged routes")
		}
	}
	canonical, err := json.Marshal(routes)
	return canonical, etag, err
}

func (g *Gateway) request(ctx context.Context, method, tag string, data []byte) (_ []byte, _ string, retErr error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+g.nativePath(), bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if method == http.MethodPatch {
		req.Header.Set("If-Match", tag)
		req.Header.Set("Content-Type", "application/json")
		req.GetBody = nil
	}
	res, err := g.client.Do(req)
	if err != nil {
		return nil, "", errors.New("cannot reach the protected gateway API")
	}
	defer func() { retErr = errors.Join(retErr, res.Body.Close()) }()
	if res.StatusCode != http.StatusOK {
		return nil, "", errors.New("gateway did not accept route operation")
	}
	out, err := io.ReadAll(io.LimitReader(res.Body, 128<<10+1))
	if err != nil || len(out) > 128<<10 {
		return nil, "", errors.New("gateway response exceeds bounds")
	}
	return out, res.Header.Get("Etag"), nil
}

type GatewaySiteStatus struct {
	Domain                 string     `json:"domain"`
	TLS                    string     `json:"tls"`
	ExpiresAt              *time.Time `json:"expires_at,omitempty"`
	HTTPStatus             int        `json:"http_status,omitempty"`
	CertificateSHA256      string     `json:"certificate_sha256,omitempty"`
	originRevisionMismatch bool
}

func (g *Gateway) CheckTLS(ctx context.Context, minimum time.Duration) ([]GatewaySiteStatus, error) {
	if minimum < 0 || minimum > 90*24*time.Hour {
		return nil, errors.New("invalid certificate lifetime threshold")
	}
	result := make([]GatewaySiteStatus, 0, len(g.sites))
	unhealthy := false
	for _, site := range g.sites {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		status := g.checkSite(ctx, site, minimum)
		result = append(result, status)
		unhealthy = unhealthy || !status.ready()
	}
	if unhealthy {
		return result, errors.New("site certificate lifetime or HTTPS health check failed")
	}
	return result, nil
}

func (s GatewaySiteStatus) ready() bool {
	return s.TLS == "valid" && s.HTTPStatus >= 200 && s.HTTPStatus < 300 && !s.originRevisionMismatch
}

func (g *Gateway) checkSite(ctx context.Context, site gatewaySite, minimum time.Duration) GatewaySiteStatus {
	status, _ := g.probeSite(ctx, site, minimum)
	return status
}

func (g *Gateway) probeSite(ctx context.Context, site gatewaySite, minimum time.Duration) (GatewaySiteStatus, *x509.Certificate) {
	status := GatewaySiteStatus{Domain: site.domain, TLS: "unavailable"}
	port := strconv.Itoa(g.profile.TLSPort)
	transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS12, ServerName: site.domain, RootCAs: g.ca,
	}, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", "127.0.0.1:"+port)
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+site.domain+":"+port+site.healthPath(), nil)
	if err != nil {
		return status, nil
	}
	res, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: noRedirect}).Do(req)
	if err != nil {
		return status, nil
	}
	if err := res.Body.Close(); err != nil {
		return status, nil
	}
	status.HTTPStatus = res.StatusCode
	status.originRevisionMismatch = !site.matchesOriginRevision(res.Header)
	if res.TLS != nil && len(res.TLS.PeerCertificates) != 0 {
		leaf := res.TLS.PeerCertificates[0]
		expiration := leaf.NotAfter.UTC().Truncate(time.Second)
		status.ExpiresAt = &expiration
		status.CertificateSHA256 = sum(leaf.Raw)
		status.TLS = "valid"
		if time.Until(expiration) <= minimum {
			status.TLS = "expires_soon"
		}
		return status, leaf
	}
	return status, nil
}

func validDomain(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return false
	}
	for _, part := range strings.Split(host, ".") {
		if !namePattern.MatchString(part) {
			return false
		}
	}
	return true
}
