package cloud

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

const LoadBalancerTLSTrafficProfileEnv = "CLOUD_MANAGER_TLS_TRAFFIC_PROFILE"

const maxTLSProbeBody = 4 << 10

var errTLSProbe = errors.New("approved load balancer traffic was not verified")

type LoadBalancerTLSTrafficProfile struct {
	Tenant     string                                `json:"tenant"`
	Project    string                                `json:"project"`
	Operation  string                                `json:"operation_id"`
	AssetID    string                                `json:"asset_id"`
	ListenerID string                                `json:"listener_id,omitempty"`
	CAPEM      string                                `json:"ca_pem,omitempty"`
	Plan       operations.LoadBalancerTLSTrafficPlan `json:"plan"`
}

func loadLoadBalancerTLSTraffic(path string, project identity.Scope, id string, target operations.LoadBalancerTLSEvidenceTarget) (*LoadBalancerTLSTrafficProfile, error) {
	if path == "" {
		return nil, nil
	}
	var profile LoadBalancerTLSTrafficProfile
	if LoadPrivateProfileWithin(path, &profile, 48<<10) != nil || profile.Tenant != project.Tenant || profile.Project != project.Project ||
		profile.Operation != id || profile.AssetID != target.Change.ID || profile.ListenerID != target.Change.ListenerID ||
		!profile.Plan.Valid() || len(profile.CAPEM) > 24<<10 {
		return nil, errors.New("load balancer traffic profile does not match the authorized operation")
	}
	return &profile, nil
}

func (p LoadBalancerTLSTrafficProfile) observe(ctx context.Context, guard func(context.Context, bool) error) (*operations.LoadBalancerTLSTrafficReport, error) {
	var roots *x509.CertPool
	if p.CAPEM != "" {
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(p.CAPEM)) {
			return nil, errTLSProbe
		}
	}
	result := &operations.LoadBalancerTLSTrafficReport{Plan: p.Plan, Samples: make([]operations.LoadBalancerTLSTrafficSample, 0, len(p.Plan.Versions))}
	for _, version := range p.Plan.Versions {
		if err := guard(ctx, false); err != nil {
			return nil, err
		}
		sample, err := observeLoadBalancerTLSVersion(ctx, roots, p.Plan, version)
		if err != nil {
			return nil, err
		}
		result.Samples = append(result.Samples, sample)
	}
	if !result.Matches(p.Plan) {
		return nil, errTLSProbe
	}
	return result, nil
}

func observeLoadBalancerTLSVersion(parent context.Context, roots *x509.CertPool, plan operations.LoadBalancerTLSTrafficPlan, name string) (operations.LoadBalancerTLSTrafficSample, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	version := operations.LoadBalancerTLSVersion(name)
	config := &tls.Config{ServerName: plan.ServerName, RootCAs: roots, MinVersion: version, MaxVersion: version,
		VerifyConnection: func(state tls.ConnectionState) error {
			if tlsProbeLeafDigest(state) != plan.LeafSPKISHA256 {
				return errTLSProbe
			}
			return nil
		}}
	if plan.HTTPS != nil {
		return observeLoadBalancerHTTPS(ctx, plan, config, name)
	}
	var dialer net.Dialer
	raw, err := dialer.DialContext(ctx, "tcp", plan.Endpoint.String())
	if err != nil {
		return operations.LoadBalancerTLSTrafficSample{}, errTLSProbe
	}
	defer func() { _ = raw.Close() }()
	conn := tls.Client(raw, config)
	if err := conn.HandshakeContext(ctx); err != nil {
		return operations.LoadBalancerTLSTrafficSample{}, errTLSProbe
	}
	return tlsProbeSample(conn.ConnectionState(), name)
}

func observeLoadBalancerHTTPS(ctx context.Context, plan operations.LoadBalancerTLSTrafficPlan, config *tls.Config, name string) (operations.LoadBalancerTLSTrafficSample, error) {
	var dialer net.Dialer
	authority := net.JoinHostPort(plan.ServerName, strconv.Itoa(int(plan.Endpoint.Port())))
	transport := &http.Transport{TLSClientConfig: config, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != authority {
				return nil, errTLSProbe
			}
			return dialer.DialContext(ctx, network, plan.Endpoint.String())
		}}
	defer transport.CloseIdleConnections()
	u := url.URL{Scheme: "https", Host: authority, Path: plan.HTTPS.Path}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return operations.LoadBalancerTLSTrafficSample{}, errTLSProbe
	}
	// RoundTrip limits the probe to this request and endpoint, including on redirects.
	response, err := transport.RoundTrip(request)
	if err != nil {
		return operations.LoadBalancerTLSTrafficSample{}, errTLSProbe
	}
	defer func() { _ = response.Body.Close() }()
	if response.TLS == nil || response.StatusCode != plan.HTTPS.Status || response.Header.Get("Content-Encoding") != "" {
		return operations.LoadBalancerTLSTrafficSample{}, errTLSProbe
	}
	sample, err := tlsProbeSample(*response.TLS, name)
	if err != nil {
		return operations.LoadBalancerTLSTrafficSample{}, err
	}
	body := sha256.New()
	count, err := io.Copy(body, io.LimitReader(response.Body, maxTLSProbeBody+1))
	if err != nil || count > maxTLSProbeBody {
		return operations.LoadBalancerTLSTrafficSample{}, errTLSProbe
	}
	sample.HTTPStatus, sample.HTTPBodySHA256 = response.StatusCode, hex.EncodeToString(body.Sum(nil))
	if sample.HTTPBodySHA256 != plan.HTTPS.BodySHA256 {
		return operations.LoadBalancerTLSTrafficSample{}, errTLSProbe
	}
	return sample, nil
}

func tlsProbeSample(state tls.ConnectionState, name string) (operations.LoadBalancerTLSTrafficSample, error) {
	if !state.HandshakeComplete || state.DidResume || state.Version != operations.LoadBalancerTLSVersion(name) {
		return operations.LoadBalancerTLSTrafficSample{}, errTLSProbe
	}
	return operations.LoadBalancerTLSTrafficSample{Version: name, CipherSuite: state.CipherSuite, LeafSPKISHA256: tlsProbeLeafDigest(state)}, nil
}

func tlsProbeLeafDigest(state tls.ConnectionState) string {
	if len(state.VerifiedChains) == 0 || len(state.PeerCertificates) == 0 {
		return ""
	}
	digest := sha256.Sum256(state.PeerCertificates[0].RawSubjectPublicKeyInfo)
	return hex.EncodeToString(digest[:])
}
