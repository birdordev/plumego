package delivery

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const gatewayCertificateLimit = 64 << 10

var errGatewayCertificate = errors.New("cannot verify the approved site certificate")

type GatewayCertificateImport struct {
	Domain      string `json:"domain"`
	Version     string `json:"version"`
	Certificate string `json:"certificate"`
	PrivateKey  string `json:"private_key"`
}

type GatewayCertificateBundle struct {
	ExpiresAt time.Time `json:"expires_at"`
	Domain    string    `json:"domain"`
	Version   string    `json:"version"`
	LeafSHA   string    `json:"leaf_sha256"`
	ChainSHA  string    `json:"chain_sha256"`
}

const (
	gatewayCertificateFile = "certificate.pem"
	gatewayPrivateKeyFile  = "private-key.pem"
	gatewayCertificateMeta = "certificate.json"
)

func ImportGatewayCertificate(profilePath, destination string) (_ GatewayCertificateBundle, retErr error) {
	var profile GatewayCertificateImport
	if err := DecodeFile(profilePath, &profile); err != nil {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	if !validDomain(profile.Domain) || !versionPattern.MatchString(profile.Version) ||
		!safeAbsolute(destination) || !namePattern.MatchString(filepath.Base(destination)) ||
		privateDirectory(filepath.Dir(destination)) != nil ||
		!safeAbsolute(profile.Certificate) || !safeAbsolute(profile.PrivateKey) || profile.Certificate == profile.PrivateKey {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	chain, key, certificates, err := readGatewayCertificatePair(profile.Certificate, profile.PrivateKey, profile.Domain)
	now := time.Now()
	if err != nil || now.Before(certificates[0].NotBefore) || !certificates[0].NotAfter.After(now) {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	bundle := describeGatewayCertificate(profile.Domain, profile.Version, chain, certificates[0])
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".site-certificate-")
	if err != nil {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	defer func() {
		if err := os.RemoveAll(stage); err != nil {
			retErr = errors.Join(retErr, errGatewayCertificate)
		}
	}()
	meta, err := json.Marshal(bundle)
	if err != nil {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	for _, entry := range []struct {
		name string
		data []byte
	}{{gatewayCertificateFile, chain}, {gatewayPrivateKeyFile, key}, {gatewayCertificateMeta, meta}} {
		if err := writeBundleFile(filepath.Join(stage, entry.name), entry.data); err != nil {
			return GatewayCertificateBundle{}, errGatewayCertificate
		}
	}
	if err := publishSnapshotDirectory(stage, destination); err != nil {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	return bundle, nil
}

func readGatewayCertificatePair(certPath, keyPath, domain string) ([]byte, []byte, []*x509.Certificate, error) {
	chain, err := readPrivate(certPath, gatewayCertificateLimit)
	if err != nil {
		return nil, nil, nil, errGatewayCertificate
	}
	key, err := readPrivate(keyPath, gatewayCertificateLimit)
	if err != nil {
		return nil, nil, nil, errGatewayCertificate
	}
	pair, err := tls.X509KeyPair(chain, key)
	if err != nil || len(pair.Certificate) == 0 || len(pair.Certificate) > 8 {
		return nil, nil, nil, errGatewayCertificate
	}
	keyBlock, extra := pem.Decode(key)
	if keyBlock == nil || len(bytes.TrimSpace(extra)) != 0 ||
		(keyBlock.Type != "PRIVATE KEY" && keyBlock.Type != "EC PRIVATE KEY" && keyBlock.Type != "RSA PRIVATE KEY") ||
		!bytes.HasPrefix(bytes.TrimSpace(key), []byte("-----BEGIN "+keyBlock.Type+"-----")) {
		return nil, nil, nil, errGatewayCertificate
	}
	certificates := make([]*x509.Certificate, 0, len(pair.Certificate))
	remaining := bytes.TrimSpace(chain)
	for _, der := range pair.Certificate {
		block, rest := pem.Decode(remaining)
		if block == nil || block.Type != "CERTIFICATE" || !bytes.Equal(block.Bytes, der) ||
			!bytes.HasPrefix(remaining, []byte("-----BEGIN CERTIFICATE-----")) {
			return nil, nil, nil, errGatewayCertificate
		}
		remaining = bytes.TrimSpace(rest)
		certificate, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, nil, nil, errGatewayCertificate
		}
		certificates = append(certificates, certificate)
	}
	leaf := certificates[0]
	if len(remaining) != 0 || leaf.IsCA || len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != domain ||
		len(leaf.IPAddresses)+len(leaf.EmailAddresses)+len(leaf.URIs) != 0 || leaf.VerifyHostname(domain) != nil {
		return nil, nil, nil, errGatewayCertificate
	}
	for i := 1; i < len(certificates); i++ {
		if certificates[i-1].CheckSignatureFrom(certificates[i]) != nil {
			return nil, nil, nil, errGatewayCertificate
		}
	}
	return chain, key, certificates, nil
}

func describeGatewayCertificate(domain, version string, chain []byte, leaf *x509.Certificate) GatewayCertificateBundle {
	return GatewayCertificateBundle{Domain: domain, Version: version, LeafSHA: sum(leaf.Raw),
		ChainSHA: sum(chain), ExpiresAt: leaf.NotAfter.UTC().Truncate(time.Second)}
}

func loadGatewayCertificate(dir, domain string, roots *x509.CertPool) (GatewayCertificateBundle, error) {
	var bundle GatewayCertificateBundle
	if !safeAbsolute(dir) || privateDirectory(dir) != nil ||
		DecodeFile(filepath.Join(dir, gatewayCertificateMeta), &bundle) != nil ||
		bundle.Domain != domain || !versionPattern.MatchString(bundle.Version) {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	chain, _, certificates, err := readGatewayCertificatePair(filepath.Join(dir, gatewayCertificateFile), filepath.Join(dir, gatewayPrivateKeyFile), domain)
	if err != nil {
		return GatewayCertificateBundle{}, err
	}
	leaf := certificates[0]
	if canonical := describeGatewayCertificate(domain, bundle.Version, chain, leaf); canonical != bundle {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	intermediates := x509.NewCertPool()
	for _, certificate := range certificates[1:] {
		intermediates.AddCert(certificate)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: domain, Roots: roots, Intermediates: intermediates}); err != nil {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	return bundle, nil
}
