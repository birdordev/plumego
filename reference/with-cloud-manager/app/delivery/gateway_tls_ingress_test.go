package delivery

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestTLSIngressPreservesTrustedCertificateOnInvalidActivation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const domain = "ingress.example.test"
	issue := func(version string) ingressCertificate {
		t.Helper()
		profile := filepath.Join(dir, version+".json")
		writeGatewayFile(t, profile, []byte(`{"domain":"ingress.example.test","version":"`+version+`"}`))
		bundlePath := filepath.Join(dir, version)
		bundle, err := GenerateGatewaySelfSignedCertificate(profile, bundlePath)
		if err != nil {
			t.Fatal(err)
		}
		return ingressCertificate{Directory: bundlePath, Bundle: bundle}
	}
	old, untrusted := issue("trusted"), issue("untrusted")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	const scope = "fixture-ingress"
	roots := filepath.Join(old.Directory, gatewayCertificateFile)
	var active atomic.Pointer[tlsIngressSnapshot]
	active.Store(&tlsIngressSnapshot{sites: map[string]ingressServingCertificate{}})
	publish := func(revision string, record ingressCertificate) {
		t.Helper()
		wrote, err := replaceTLSIngressState(root, tlsIngressState{Scope: scope, Revision: revision,
			Sites: map[string]ingressCertificate{domain: record}})
		if err != nil || !wrote {
			t.Fatalf("cannot publish fixture ingress state: %t %v", wrote, err)
		}
	}
	first := rand.Text()
	publish(first, old)
	if err := refreshTLSIngress(scope, roots, root, &active); err != nil {
		t.Fatal(err)
	}
	assertOld := func() {
		t.Helper()
		if current := active.Load().sites[domain]; current.record != old || current.pair == nil {
			t.Fatal("the originally trusted certificate was replaced or dropped")
		}
	}
	assertOld()
	publish(first, untrusted)
	if err := refreshTLSIngress(scope, roots, root, &active); err == nil {
		t.Fatal("a changed certificate with the same revision was accepted")
	}
	assertOld()
	publish(rand.Text(), untrusted)
	if err := refreshTLSIngress(scope, roots, root, &active); err == nil {
		t.Fatal("an untrusted certificate became active")
	}
	assertOld()
	if err := root.Remove(tlsIngressStateFile); err != nil {
		t.Fatal(err)
	}
	if err := refreshTLSIngress(scope, roots, root, &active); err == nil {
		t.Fatal("deleting the state file did not report an error")
	}
	assertOld()
	publish(rand.Text(), old)
	if err := refreshTLSIngress(scope, roots, root, &active); err != nil {
		t.Fatal(err)
	}
	assertOld()

	_, trustedHash, err := loadGatewayTrust(roots)
	if err != nil {
		t.Fatal(err)
	}
	gateway := Gateway{caHash: trustedHash, profile: GatewayProfile{RootCA: roots, TLSIngress: &GatewayTLSIngress{StateDir: dir}}}
	if err := gateway.checkTLSIngressAuthority(root); err != nil {
		t.Fatal(err)
	}
	otherTrust, err := os.ReadFile(filepath.Join(untrusted.Directory, gatewayCertificateFile))
	if err != nil {
		t.Fatal(err)
	}
	writeGatewayFile(t, roots, otherTrust)
	if err := gateway.checkTLSIngressAuthority(root); err == nil {
		t.Fatal("certificate reconciliation used outdated trust")
	}
}
