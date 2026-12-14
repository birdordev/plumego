package delivery

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type GatewaySelfSignedIssuanceProfile struct {
	Gateway string `json:"gateway_profile"`
	Bundle  string `json:"certificate_bundle"`
	GatewaySelfSignedCertificateProfile
}

type GatewaySelfSignedTarget struct {
	Gateway        string `json:"gateway"`
	GatewayVersion string `json:"gateway_version"`
	Domain         string `json:"domain"`
	Version        string `json:"version"`
	ValidDays      int    `json:"valid_days"`
	Generation     string `json:"generation"`
}

type GatewaySelfSignedManifest struct {
	Domain            string `json:"domain"`
	GatewayVersion    string `json:"gateway_version"`
	ValidDays         int    `json:"valid_days"`
	CatalogGeneration string `json:"catalog_generation"`
}

func (t GatewaySelfSignedTarget) ConsoleKey() string {
	return sum([]byte(strings.Join([]string{"site-self-signed-target-v1", t.Gateway, t.Domain, t.Version}, "\x00")))
}

func (t GatewaySelfSignedTarget) Valid() bool {
	return namePattern.MatchString(t.Gateway) && versionPattern.MatchString(t.Version) &&
		t.manifest().valid()
}

func (t GatewaySelfSignedTarget) manifest() GatewaySelfSignedManifest {
	return GatewaySelfSignedManifest{Domain: t.Domain, GatewayVersion: t.GatewayVersion,
		ValidDays: t.ValidDays, CatalogGeneration: t.Generation}
}

func (m GatewaySelfSignedManifest) valid() bool {
	return validDomain(m.Domain) && versionPattern.MatchString(m.GatewayVersion) &&
		m.ValidDays >= 1 && m.ValidDays <= 90 && hexDigestPattern.MatchString(m.CatalogGeneration)
}

func ParseGatewaySelfSignedManifest(raw string) (GatewaySelfSignedManifest, error) {
	var manifest GatewaySelfSignedManifest
	if len(raw) > 1024 || decodeSiteJSON([]byte(raw), &manifest) != nil || !manifest.valid() {
		return manifest, errGatewayCertificate
	}
	canonical, err := json.Marshal(manifest)
	if err != nil || string(canonical) != raw {
		return manifest, errGatewayCertificate
	}
	return manifest, nil
}

func (t GatewaySelfSignedTarget) Intent() (GatewayCertificateIntent, error) {
	if !t.Valid() {
		return GatewayCertificateIntent{}, errGatewayCertificate
	}
	raw, err := json.Marshal(t.manifest())
	if err != nil {
		return GatewayCertificateIntent{}, err
	}
	baseline := sum([]byte("site-self-signed-empty-v1\x00" + t.Generation))
	fingerprint := sum([]byte(strings.Join([]string{"site-self-signed-issuance-v1", t.Gateway, t.Version,
		t.Generation, baseline, string(raw)}, "\x00")))
	return GatewayCertificateIntent{Gateway: t.Gateway, Version: t.Version, SHA256: fingerprint,
		ArtifactSHA256: t.Generation, BaselineSHA256: baseline, Manifest: string(raw)}, nil
}

func DescribeGatewaySelfSignedTarget(path string) (GatewaySelfSignedTarget, error) {
	_, target, err := loadGatewaySelfSignedTarget(path)
	return target, err
}

func loadGatewaySelfSignedTarget(path string) (GatewaySelfSignedIssuanceProfile, GatewaySelfSignedTarget, error) {
	var profile GatewaySelfSignedIssuanceProfile
	if err := DecodeFile(path, &profile); err != nil || !safeAbsolute(profile.Gateway) ||
		!validGatewayCertificateDestination(profile.Bundle) || !validDomain(profile.Domain) ||
		!versionPattern.MatchString(profile.Version) || profile.ValidDays < 1 || profile.ValidDays > 90 {
		return profile, GatewaySelfSignedTarget{}, errGatewayCertificate
	}
	gateway, err := LoadGateway(profile.Gateway)
	if err != nil || gateway.profile.Lifecycle != "" {
		return profile, GatewaySelfSignedTarget{}, errGatewayCertificate
	}
	for _, site := range gateway.sites {
		if site.domain != profile.Domain {
			continue
		}
		generation := sum([]byte(strings.Join([]string{"site-self-signed-policy-v1", gateway.fingerprint("").ArtifactSHA256,
			profile.Domain, profile.Version, profile.Bundle, strconv.Itoa(profile.ValidDays)}, "\x00")))
		return profile, GatewaySelfSignedTarget{Gateway: gateway.profile.Name, GatewayVersion: gateway.profile.Version,
			Domain: profile.Domain, Version: profile.Version, ValidDays: profile.ValidDays, Generation: generation}, nil
	}
	return profile, GatewaySelfSignedTarget{}, errGatewayCertificate
}

func PlanGatewaySelfSignedPreflight(path, generation string) (GatewayCertificateIntent, error) {
	profile, target, err := loadGatewaySelfSignedTarget(path)
	if err != nil || target.Generation != generation {
		return GatewayCertificateIntent{}, errGatewayCertificate
	}
	if _, err := os.Lstat(profile.Bundle); !errors.Is(err, os.ErrNotExist) {
		return GatewayCertificateIntent{}, errGatewayCertificate
	}
	return target.Intent()
}

func ExecuteGatewaySelfSigned(ctx context.Context, path, operation string, approved GatewayCertificateIntent, execute bool,
	authorize func(context.Context) error,
) (GatewayCertificateBundle, bool, error) {
	profile, target, err := loadGatewaySelfSignedTarget(path)
	if err != nil || operation == "" {
		return GatewayCertificateBundle{}, false, errGatewayCertificate
	}
	expected, err := target.Intent()
	if err != nil || expected != approved {
		return GatewayCertificateBundle{}, false, errGatewayCertificate
	}
	stamp := sha256.Sum256([]byte("site-self-signed-operation-v1\x00" + operation + "\x00" + approved.SHA256))
	serial := new(big.Int).SetBytes(stamp[:19])
	serial.SetBit(serial, 151, 1)
	if !execute {
		bundle, err := readGatewaySelfSignedIssuance(profile, serial)
		return bundle, false, err
	}
	if _, err := os.Lstat(profile.Bundle); !errors.Is(err, os.ErrNotExist) || authorize == nil {
		return GatewayCertificateBundle{}, false, errGatewayCertificate
	}
	if err := authorize(ctx); err != nil {
		return GatewayCertificateBundle{}, false, &OperationPhaseError{Phase: "authorization", Err: err}
	}
	rechecked, current, err := loadGatewaySelfSignedTarget(path)
	if err != nil || current != target || rechecked != profile {
		return GatewayCertificateBundle{}, false, &OperationPhaseError{Phase: "certificate_precondition", Err: errGatewayCertificate}
	}
	if err := ctx.Err(); err != nil {
		return GatewayCertificateBundle{}, false, err
	}
	_, writeErr := generateGatewaySelfSignedCertificate(profile.GatewaySelfSignedCertificateProfile, profile.Bundle, serial)
	bundle, readErr := readGatewaySelfSignedIssuance(profile, serial)
	return bundle, true, errors.Join(writeErr, readErr)
}

func readGatewaySelfSignedIssuance(p GatewaySelfSignedIssuanceProfile, serial *big.Int) (GatewayCertificateBundle, error) {
	var stored GatewayCertificateBundle
	if privateDirectory(p.Bundle) != nil || DecodeFile(filepath.Join(p.Bundle, gatewayCertificateMeta), &stored) != nil {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	chain, key, certificates, err := readGatewayCertificatePair(filepath.Join(p.Bundle, gatewayCertificateFile),
		filepath.Join(p.Bundle, gatewayPrivateKeyFile), p.Domain)
	defer clear(key)
	if err != nil || len(certificates) != 1 {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	leaf := certificates[0]
	bundle := describeGatewayCertificate(p.Domain, p.Version, chain, leaf)
	if bundle != stored || !bundle.SelfSigned || leaf.SerialNumber.Cmp(serial) != 0 ||
		leaf.NotAfter.Sub(leaf.NotBefore) != time.Duration(p.ValidDays)*24*time.Hour {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	if err := verifyGatewayCertificate(certificates, p.Domain, roots); err != nil {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	return bundle, nil
}
