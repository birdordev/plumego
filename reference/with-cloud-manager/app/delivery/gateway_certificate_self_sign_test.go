package delivery

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGatewaySelfSignedCertificateBundle(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(root, "self-sign.json")
	writeGatewayFile(t, profile, []byte(`{"domain":"internal.example.test","version":"v1","valid_days":2}`))
	destination := filepath.Join(root, "site-v1")
	bundle, err := GenerateGatewaySelfSignedCertificate(profile, destination)
	if err != nil || !bundle.SelfSigned || bundle.Domain != "internal.example.test" || bundle.Version != "v1" {
		t.Fatalf("unexpected certificate bundle: %+v %v", bundle, err)
	}
	for _, name := range []string{gatewayCertificateFile, gatewayPrivateKeyFile, gatewayCertificateMeta} {
		info, err := os.Stat(filepath.Join(destination, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("incorrect permissions on %s: %o", name, info.Mode().Perm())
		}
	}
	chain, _, certificates, err := readGatewayCertificatePair(filepath.Join(destination, gatewayCertificateFile),
		filepath.Join(destination, gatewayPrivateKeyFile), bundle.Domain)
	if err != nil || len(certificates) != 1 {
		t.Fatalf("invalid certificate or key material: %v", err)
	}
	leaf := certificates[0]
	if leaf.IsCA || leaf.KeyUsage != x509.KeyUsageDigitalSignature ||
		len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth ||
		leaf.NotAfter.Sub(leaf.NotBefore) != 48*time.Hour ||
		leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) != nil {
		t.Fatal("unexpected self-signed leaf profile")
	}
	roots := x509.NewCertPool()
	if _, err := loadGatewayCertificate(destination, bundle.Domain, roots); err == nil {
		t.Fatal("untrusted self-signed certificate was accepted")
	}
	if !roots.AppendCertsFromPEM(chain) {
		t.Fatal("generated certificate is not a usable trust anchor")
	}
	if _, err := GenerateGatewaySelfSignedCertificate(profile, destination); err == nil {
		t.Fatal("an existing certificate version was overwritten")
	}
	if loaded, err := loadGatewayCertificate(destination, bundle.Domain, roots); err != nil || loaded != bundle {
		t.Fatalf("the original trusted certificate changed: %+v %v", loaded, err)
	}

	// 支持升级前已导入的自签制品，保持原计划字段。
	legacy := bundle
	legacy.SelfSigned = false
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	writeGatewayFile(t, filepath.Join(destination, gatewayCertificateMeta), raw)
	if loaded, err := loadGatewayCertificate(destination, bundle.Domain, roots); err != nil || loaded != legacy {
		t.Fatalf("legacy self-signed certificate did not retain its metadata: %+v %v", loaded, err)
	}
}

func TestGatewaySelfSignedCertificateRejectsInvalidProfiles(t *testing.T) {
	for _, tc := range []struct{ name, profile string }{
		{"wildcard", `{"domain":"*.example.test","version":"v1"}`},
		{"address", `{"domain":"127.0.0.1","version":"v1"}`},
		{"invalid-version", `{"domain":"site.example.test","version":"../v1"}`},
		{"excessive-lifetime", `{"domain":"site.example.test","version":"v1","valid_days":91}`},
		{"negative-lifetime", `{"domain":"site.example.test","version":"v1","valid_days":-1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Chmod(root, 0700); err != nil {
				t.Fatal(err)
			}
			path, destination := filepath.Join(root, "profile.json"), filepath.Join(root, "new-version")
			writeGatewayFile(t, path, []byte(tc.profile))
			if _, err := GenerateGatewaySelfSignedCertificate(path, destination); err == nil {
				t.Fatal("invalid self-sign profile was accepted")
			}
			if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid profile left a certificate bundle: %v", err)
			}
		})
	}
}
