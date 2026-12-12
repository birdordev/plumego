package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

type GatewayCertificateBindingProfile struct {
	Gateway string `json:"gateway_profile"`
	Domain  string `json:"domain"`
	Version string `json:"version"`
	Bundle  string `json:"certificate_bundle"`
}

type GatewayCertificateManifest struct {
	ExpiresAt         time.Time `json:"expires_at"`
	Domain            string    `json:"domain"`
	GatewayVersion    string    `json:"gateway_version"`
	LeafSHA           string    `json:"leaf_sha256"`
	PreviousSHA       string    `json:"previous_leaf_sha256,omitempty"`
	CatalogGeneration string    `json:"catalog_generation,omitempty"`
	SelfSigned        bool      `json:"self_signed,omitempty"`
	TLSIngress        bool      `json:"tls_ingress,omitempty"`
}

type GatewayCertificateIntent struct {
	Gateway, Version, SHA256, ArtifactSHA256, BaselineSHA256, Manifest string
}

type gatewayCertificateBinding struct {
	gateway *Gateway
	site    gatewaySite
	bundle  GatewayCertificateBundle
	dir     string
}

func ParseGatewayCertificateManifest(raw string) (GatewayCertificateManifest, error) {
	var m GatewayCertificateManifest
	if len(raw) > 2048 || decodeSiteJSON([]byte(raw), &m) != nil || !validDomain(m.Domain) ||
		!versionPattern.MatchString(m.GatewayVersion) || !hexDigestPattern.MatchString(m.LeafSHA) ||
		(m.PreviousSHA != "" && (!hexDigestPattern.MatchString(m.PreviousSHA) || m.PreviousSHA == m.LeafSHA)) ||
		(m.CatalogGeneration != "" && !hexDigestPattern.MatchString(m.CatalogGeneration)) ||
		!validRecoveryProtectionDeadline(m.ExpiresAt) {
		return m, errGatewayCertificate
	}
	m.ExpiresAt = m.ExpiresAt.UTC()
	body, err := json.Marshal(m)
	if err != nil || raw != string(body) {
		return m, errGatewayCertificate
	}
	return m, nil
}

func GatewayCertificateFingerprint(gateway, version, artifact, baseline, manifest string) string {
	return sum([]byte(strings.Join([]string{"site-certificate-binding-v1", gateway, version, artifact, baseline, manifest}, "\x00")))
}

func PlanGatewayCertificate(ctx context.Context, path string) (GatewayCertificateIntent, error) {
	return planGatewayCertificate(ctx, path, "")
}

func planGatewayCertificate(ctx context.Context, path, generation string) (GatewayCertificateIntent, error) {
	binding, err := loadGatewayCertificateBinding(path)
	if err != nil {
		return GatewayCertificateIntent{}, err
	}
	if binding.gateway.profile.TLSIngress != nil {
		return binding.planTLSIngress(ctx, generation)
	}
	_, intent, err := binding.prepare(ctx, generation)
	return intent, err
}

func ExecuteGatewayCertificate(ctx context.Context, path string, approved GatewayCertificateIntent, execute bool,
	authorize func(context.Context) error,
) (string, bool, error) {
	b, err := loadGatewayCertificateBinding(path)
	if err != nil {
		return "", false, err
	}
	manifest, err := ParseGatewayCertificateManifest(approved.Manifest)
	if err != nil {
		return "", false, err
	}
	expected, err := b.intent(approved.BaselineSHA256, manifest.PreviousSHA, manifest.CatalogGeneration)
	if err != nil || approved != expected {
		return "", false, errGatewayCertificate
	}
	if b.gateway.profile.TLSIngress != nil {
		return b.bindTLSIngress(ctx, path, approved, manifest, execute, authorize)
	}
	if !execute {
		cfg, err := b.gateway.certificateConfig(ctx, b.site.domain)
		if err != nil || !b.selected(cfg) || !b.active(ctx) {
			return "", false, errors.Join(errGatewayCertificate, err)
		}
		return "bound", false, nil
	}
	cfg, current, err := b.prepare(ctx, manifest.CatalogGeneration)
	if err != nil || current != approved || authorize == nil {
		return "", false, errors.Join(errGatewayCertificate, err)
	}
	desired, err := cfg.desired(b.site.domain, b.dir)
	if err != nil {
		return "", false, err
	}
	if err := authorize(ctx); err != nil {
		return "", false, &OperationPhaseError{Phase: "authorization", Err: err}
	}
	rechecked, err := loadGatewayCertificateBinding(path)
	if err != nil || rechecked.dir != b.dir || rechecked.bundle != b.bundle ||
		rechecked.gateway.fingerprint("").ArtifactSHA256 != b.gateway.fingerprint("").ArtifactSHA256 {
		return "", false, &OperationPhaseError{Phase: "certificate_precondition", Err: errors.Join(errGatewayCertificate, err)}
	}
	_, _, writeErr := b.gateway.certificateRequest(ctx, "PATCH", cfg.etag, desired)
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	observed, readErr := b.gateway.certificateConfig(readCtx, b.site.domain)
	if readErr != nil {
		return "", true, errors.Join(writeErr, readErr)
	}
	if bytes.Equal(observed.body, desired) && b.active(readCtx) {
		return "bound", true, writeErr
	}
	if bytes.Equal(observed.body, cfg.body) && b.oldCertificateVisible(readCtx, manifest.PreviousSHA) {
		return "rolled_back", true, errors.Join(errGatewayCertificate, writeErr)
	}
	if !bytes.Equal(observed.body, desired) {
		return "", true, errors.Join(errGatewayCertificate, writeErr)
	}
	return b.restore(ctx, observed.etag, cfg, manifest.PreviousSHA, writeErr)
}

func loadGatewayCertificateBinding(path string) (gatewayCertificateBinding, error) {
	var p GatewayCertificateBindingProfile
	var binding gatewayCertificateBinding
	if err := DecodeFile(path, &p); err != nil || !validDomain(p.Domain) || !versionPattern.MatchString(p.Version) || !safeAbsolute(p.Gateway) {
		return binding, errGatewayCertificate
	}
	g, err := LoadGateway(p.Gateway)
	if err != nil || g.profile.Lifecycle != "" {
		return binding, errGatewayCertificate
	}
	for _, site := range g.sites {
		if site.domain == p.Domain {
			bundle, err := loadGatewayCertificate(p.Bundle, p.Domain, g.ca)
			if err != nil || bundle.Version != p.Version {
				return binding, errGatewayCertificate
			}
			return gatewayCertificateBinding{gateway: g, site: site, bundle: bundle, dir: p.Bundle}, nil
		}
	}
	return binding, errGatewayCertificate
}

func (b gatewayCertificateBinding) prepare(ctx context.Context, generation string) (gatewayCertificateConfig, GatewayCertificateIntent, error) {
	cfg, err := b.gateway.certificateConfig(ctx, b.site.domain)
	if err != nil {
		return cfg, GatewayCertificateIntent{}, err
	}
	if _, err := CheckHealth(ctx, b.site.bundle); err != nil {
		return cfg, GatewayCertificateIntent{}, errGatewayCertificate
	}
	previous := b.gateway.checkSite(ctx, b.site, 0).CertificateSHA256
	if previous == b.bundle.LeafSHA {
		return cfg, GatewayCertificateIntent{}, errGatewayCertificate
	}
	previousFileSHA, previousLeaf, err := cfg.previousCertificate(b.site.domain)
	if err != nil || (cfg.position >= 0 && previous != "" && previous != previousLeaf) {
		return cfg, GatewayCertificateIntent{}, errGatewayCertificate
	}
	cfg.previousChainSHA = previousFileSHA
	baseline := sum([]byte(strings.Join([]string{cfg.etag, b.gateway.fingerprint("").ArtifactSHA256, b.dir, previousFileSHA}, "\x00")))
	intent, err := b.intent(baseline, previous, generation)
	return cfg, intent, err
}

func (cfg gatewayCertificateConfig) previousCertificate(domain string) (string, string, error) {
	if cfg.position >= 0 {
		var entry caddyCertificateFile
		if json.Unmarshal(cfg.entries[cfg.position], &entry) != nil {
			return "", "", errGatewayCertificate
		}
		chain, _, certificates, err := readGatewayCertificatePair(entry.Certificate, entry.Key, domain)
		if err != nil {
			return "", "", errGatewayCertificate
		}
		return sum(chain), sum(certificates[0].Raw), nil
	}
	return "", "", nil
}

func (b gatewayCertificateBinding) intent(baseline, previous, generation string) (GatewayCertificateIntent, error) {
	if !hexDigestPattern.MatchString(baseline) || previous == b.bundle.LeafSHA ||
		generation != "" && generation != b.consoleTarget().Generation {
		return GatewayCertificateIntent{}, errGatewayCertificate
	}
	m := GatewayCertificateManifest{Domain: b.site.domain, GatewayVersion: b.gateway.profile.Version,
		ExpiresAt: b.bundle.ExpiresAt, LeafSHA: b.bundle.LeafSHA, PreviousSHA: previous, CatalogGeneration: generation,
		SelfSigned: b.bundle.SelfSigned, TLSIngress: b.gateway.profile.TLSIngress != nil}
	body, err := json.Marshal(m)
	if err != nil {
		return GatewayCertificateIntent{}, errGatewayCertificate
	}
	key, version := b.gateway.profile.Name, b.bundle.Version
	fingerprint := GatewayCertificateFingerprint(key, version, b.bundle.ChainSHA, baseline, string(body))
	return GatewayCertificateIntent{Gateway: key, Version: version, SHA256: fingerprint,
		ArtifactSHA256: b.bundle.ChainSHA, BaselineSHA256: baseline, Manifest: string(body)}, nil
}

func (b gatewayCertificateBinding) selected(cfg gatewayCertificateConfig) bool {
	if cfg.position < 0 {
		return false
	}
	var mounted caddyCertificateFile
	return json.Unmarshal(cfg.entries[cfg.position], &mounted) == nil &&
		mounted.Certificate == filepath.Join(b.dir, gatewayCertificateFile) && mounted.Key == filepath.Join(b.dir, gatewayPrivateKeyFile)
}

func (b gatewayCertificateBinding) active(ctx context.Context) bool {
	status := b.gateway.checkSite(ctx, b.site, 0)
	return status.CertificateSHA256 == b.bundle.LeafSHA && status.TLS == "valid" && status.HTTPStatus >= 200 && status.HTTPStatus < 300
}

func (b gatewayCertificateBinding) oldCertificateVisible(ctx context.Context, expected string) bool {
	status := b.gateway.checkSite(ctx, b.site, 0)
	return status.CertificateSHA256 == expected && ctx.Err() == nil
}

func (b gatewayCertificateBinding) restore(ctx context.Context, etag string, backup gatewayCertificateConfig, previous string, writeErr error) (string, bool, error) {
	chain, _, err := backup.previousCertificate(b.site.domain)
	if err != nil || chain != backup.previousChainSHA {
		return "", true, &OperationPhaseError{Phase: "rollback", Err: errors.Join(errGatewayCertificate, writeErr)}
	}
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	_, _, rollbackErr := b.gateway.certificateRequest(restoreCtx, "PATCH", etag, backup.body)
	restored, err := b.gateway.certificateConfig(restoreCtx, b.site.domain)
	if err != nil || !bytes.Equal(restored.body, backup.body) || !b.oldCertificateVisible(restoreCtx, previous) {
		return "", true, &OperationPhaseError{Phase: "rollback", Err: errors.Join(errGatewayCertificate, writeErr, rollbackErr, err)}
	}
	return "rolled_back", true, errors.Join(errGatewayCertificate, writeErr, rollbackErr)
}
