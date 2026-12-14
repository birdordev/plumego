package delivery

import (
	"context"
	"strings"
)

type GatewayACMETarget struct {
	Domain                 string `json:"domain"`
	Gateway                string `json:"gateway"`
	GatewayVersion         string `json:"gateway_version"`
	Version                string `json:"version"`
	IssuerOrigin           string `json:"issuer_origin"`
	Challenge              string `json:"challenge"`
	DNSProvider            string `json:"dns_provider,omitempty"`
	ArtifactSHA256         string `json:"artifact_sha256"`
	Generation             string `json:"generation"`
	TLSIngress             bool   `json:"tls_ingress,omitempty"`
	PreviousAccountVersion string `json:"previous_account_version,omitempty"`
}

func (t GatewayACMETarget) ConsoleKey() string {
	return sum([]byte(strings.Join([]string{"site-acme-target", t.Gateway, t.Domain, t.Version}, "\x00")))
}

func (t GatewayACMETarget) Valid() bool {
	m := GatewayACMEManifest{Domain: t.Domain, GatewayVersion: t.GatewayVersion, IssuerOrigin: t.IssuerOrigin, Challenge: t.Challenge, DNSProvider: t.DNSProvider,
		TLSIngress: t.TLSIngress, PreviousAccountVersion: t.PreviousAccountVersion}
	return m.valid() && namePattern.MatchString(t.Gateway) && versionPattern.MatchString(t.Version) && t.PreviousAccountVersion != t.Version &&
		hexDigestPattern.MatchString(t.ArtifactSHA256) && t.Generation == acmeCatalogGeneration(t.ArtifactSHA256)
}

func acmeCatalogGeneration(artifact string) string {
	return sum([]byte("site-acme-catalog-v1\x00" + artifact))
}

func DescribeGatewayACMETarget(path string) (GatewayACMETarget, error) {
	a, err := loadGatewayACME(path)
	if err != nil {
		return GatewayACMETarget{}, err
	}
	return GatewayACMETarget{Domain: a.manifest.Domain, Gateway: a.gateway.profile.Name, GatewayVersion: a.manifest.GatewayVersion,
		Version: a.profile.Version, IssuerOrigin: a.manifest.IssuerOrigin, Challenge: a.manifest.Challenge,
		DNSProvider: a.manifest.DNSProvider, TLSIngress: a.manifest.TLSIngress,
		ArtifactSHA256: a.artifact, Generation: acmeCatalogGeneration(a.artifact), PreviousAccountVersion: a.manifest.PreviousAccountVersion}, nil
}

func PlanGatewayACMEPreflight(ctx context.Context, path, generation string) (GatewayCertificateIntent, error) {
	if !hexDigestPattern.MatchString(generation) {
		return GatewayCertificateIntent{}, errGatewayACME
	}
	return planGatewayACME(ctx, path, generation)
}
