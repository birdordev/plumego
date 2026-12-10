package delivery

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGatewayFlagsCertificateRenewalWindow(t *testing.T) {
	now := time.Now()
	key, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"site.example.test"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	certificate, err := x509.CreateCertificate(rand.Reader, leaf, leaf, key, private)
	if err != nil {
		t.Fatal(err)
	}
	trusted, err := x509.ParseCertificate(certificate)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{certificate}, PrivateKey: private}}}
	server.StartTLS()
	defer server.Close()
	ca := x509.NewCertPool()
	ca.AddCert(trusted)
	port := server.Listener.Addr().(*net.TCPAddr).Port
	g := Gateway{profile: GatewayProfile{TLSPort: port}, ca: ca,
		sites: []gatewaySite{{domain: "site.example.test", bundle: ComposeBundle{Application: testApp()}}}}
	report, err := g.CheckTLS(t.Context(), 24*time.Hour)
	if err == nil || len(report) != 1 || report[0].TLS != "expires_soon" || report[0].HTTPStatus != http.StatusNoContent {
		t.Fatalf("short-lived certificate was not detected: %+v %v", report, err)
	}
	report, err = g.CheckTLS(t.Context(), 0)
	if err != nil || len(report) != 1 || report[0].TLS != "valid" {
		t.Fatalf("existing HTTPS service did not remain healthy: %+v %v", report, err)
	}
}
