package delivery

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"time"
)

type GatewaySelfSignedCertificateProfile struct {
	Domain    string `json:"domain"`
	Version   string `json:"version"`
	ValidDays int    `json:"valid_days,omitempty"`
}

func GenerateGatewaySelfSignedCertificate(profilePath, destination string) (GatewayCertificateBundle, error) {
	var profile GatewaySelfSignedCertificateProfile
	if err := DecodeFile(profilePath, &profile); err != nil || !validDomain(profile.Domain) ||
		!versionPattern.MatchString(profile.Version) || profile.ValidDays < 0 || profile.ValidDays > 90 ||
		!validGatewayCertificateDestination(destination) {
		return GatewayCertificateBundle{}, errGatewayCertificate
	}
	return generateGatewaySelfSignedCertificate(profile, destination, nil)
}

func generateGatewaySelfSignedCertificate(profile GatewaySelfSignedCertificateProfile, destination string, serial *big.Int) (GatewayCertificateBundle, error) {
	if profile.ValidDays == 0 {
		profile.ValidDays = 30
	}
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return GatewayCertificateBundle{}, &OperationPhaseError{Phase: "certificate_key_generation", Err: err}
	}
	notBefore := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	template := &x509.Certificate{
		SerialNumber: serial,
		DNSNames:     []string{profile.Domain}, NotBefore: notBefore, NotAfter: notBefore.AddDate(0, 0, profile.ValidDays),
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	if err != nil {
		return GatewayCertificateBundle{}, &OperationPhaseError{Phase: "certificate_signing", Err: err}
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return GatewayCertificateBundle{}, &OperationPhaseError{Phase: "certificate_encoding", Err: err}
	}
	raw, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return GatewayCertificateBundle{}, &OperationPhaseError{Phase: "certificate_key_encoding", Err: err}
	}
	chain := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	key := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})
	clear(raw)
	defer clear(key)
	bundle := describeGatewayCertificate(profile.Domain, profile.Version, chain, leaf)
	return publishGatewayCertificate(destination, bundle, chain, key)
}
