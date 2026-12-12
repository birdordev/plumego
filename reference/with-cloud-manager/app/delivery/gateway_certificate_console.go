package delivery

import (
	"context"
	"strings"
)

type GatewayCertificateTarget struct {
	GatewayCertificateBundle
	Gateway        string `json:"gateway"`
	GatewayVersion string `json:"gateway_version"`
	Generation     string `json:"generation"`
	TLSIngress     bool   `json:"tls_ingress,omitempty"`
}

func (t GatewayCertificateTarget) ConsoleKey() string {
	return sum([]byte(strings.Join([]string{"site-certificate-target", t.Gateway, t.Domain, t.Version}, "\x00")))
}

func (t GatewayCertificateTarget) Valid() bool {
	return namePattern.MatchString(t.Gateway) && versionPattern.MatchString(t.GatewayVersion) &&
		validDomain(t.Domain) && versionPattern.MatchString(t.Version) && hexDigestPattern.MatchString(t.LeafSHA) &&
		hexDigestPattern.MatchString(t.ChainSHA) && hexDigestPattern.MatchString(t.Generation) && validRecoveryProtectionDeadline(t.ExpiresAt)
}

func (b gatewayCertificateBinding) consoleTarget() GatewayCertificateTarget {
	pieces := []string{"site-certificate-catalog-v1", b.gateway.fingerprint("").ArtifactSHA256,
		b.site.domain, b.bundle.Version, b.bundle.ChainSHA, b.dir}
	if b.bundle.SelfSigned {
		pieces = append(pieces, "self-signed")
	}
	gen := sum([]byte(strings.Join(pieces, "\x00")))
	return GatewayCertificateTarget{GatewayCertificateBundle: b.bundle,
		Gateway: b.gateway.profile.Name, GatewayVersion: b.gateway.profile.Version, Generation: gen, TLSIngress: b.gateway.profile.TLSIngress != nil}
}

func DescribeGatewayCertificateTarget(path string) (GatewayCertificateTarget, error) {
	b, err := loadGatewayCertificateBinding(path)
	if err != nil {
		return GatewayCertificateTarget{}, err
	}
	return b.consoleTarget(), nil
}

func PlanGatewayCertificatePreflight(ctx context.Context, path, generation string) (GatewayCertificateIntent, error) {
	if !hexDigestPattern.MatchString(generation) {
		return GatewayCertificateIntent{}, errGatewayCertificate
	}
	return planGatewayCertificate(ctx, path, generation)
}
