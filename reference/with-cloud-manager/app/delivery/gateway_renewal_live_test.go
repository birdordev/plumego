package delivery

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveCaddyCertificateRenewalFailure(t *testing.T) {
	binary := os.Getenv("CMP_TEST_DELIVERY_CADDY")
	if binary == "" {
		t.Skip("CMP_TEST_DELIVERY_CADDY is unset")
	}
	if os.Geteuid() == 0 {
		t.Skip("certificate storage failure requires non-root Caddy")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 135*time.Second)
	defer cancel()
	root := t.TempDir()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	const domain = "renewal.example.test"
	config := fmt.Appendf(nil, `{
		"admin":{"disabled":true},
		"apps":{
			"pki":{"certificate_authorities":{"local":{"install_trust":false}}},
			"tls":{"automation":{"renew_interval":"1s","policies":[{
				"subjects":[%q],"issuers":[{"module":"internal","lifetime":"3m"}],"renewal_window_ratio":0.90
			}]}},
			"http":{"servers":{"sites":{"listen":["127.0.0.1:%d"],
				"automatic_https":{"disable_redirects":true},
				"routes":[{"match":[{"host":[%q]}],"handle":[{"handler":"static_response","status_code":204}]}]
			}}}
		}
	}`, domain, port, domain)
	path := filepath.Join(root, "caddy.json")
	writeGatewayFile(t, path, config)
	log, err := os.Create(filepath.Join(root, "caddy.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	cmd := exec.CommandContext(ctx, binary, "run", "--config", path)
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+root, "XDG_DATA_HOME="+root)
	output := io.MultiWriter(log, os.Stderr)
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	app := testApp()
	gateway := Gateway{profile: GatewayProfile{TLSPort: port}, sites: []gatewaySite{{domain: domain, bundle: ComposeBundle{Application: app}}}}
	ca := filepath.Join(root, "caddy", "pki", "authorities", "local", "root.crt")
	certDir := filepath.Join(root, "caddy", "certificates", "local", domain)
	var original time.Time
	var originalSHA string
	waitForRenewalDrill(t, ctx, "initial trusted certificate", 15*time.Second, func() bool {
		pem, err := os.ReadFile(ca)
		if err != nil {
			return false
		}
		gateway.ca = x509.NewCertPool()
		if !gateway.ca.AppendCertsFromPEM(pem) {
			return false
		}
		rows, err := gateway.CheckTLS(ctx, 0)
		if err != nil || len(rows) != 1 || rows[0].HTTPStatus != http.StatusNoContent || rows[0].ExpiresAt == nil {
			return false
		}
		original = *rows[0].ExpiresAt
		originalSHA = rows[0].CertificateSHA256
		if !hexDigestPattern.MatchString(originalSHA) {
			t.Fatal("trusted certificate fingerprint missing")
		}
		return true
	})
	restoreStorage := makeRenewalStorageReadOnly(t, certDir)
	waitForRenewalDrill(t, ctx, "Caddy rejected certificate renewal during the storage failure", 28*time.Second, func() bool {
		return hasCaddyRenewalStorageError(log.Name(), domain)
	})
	const threshold = 166 * time.Second
	rows, err := gateway.CheckTLS(ctx, threshold)
	if err == nil || len(rows) != 1 || rows[0].TLS != "expires_soon" || rows[0].HTTPStatus != http.StatusNoContent ||
		rows[0].ExpiresAt == nil || !rows[0].ExpiresAt.Equal(original) || rows[0].CertificateSHA256 != originalSHA {
		t.Fatalf("the old certificate did not remain usable with a renewal warning: %+v %v", rows, err)
	}
	if err := restoreStorage(); err != nil {
		t.Fatal(err)
	}
	waitForRenewalDrill(t, ctx, "renewed certificate clears the warning", 90*time.Second, func() bool {
		rows, err := gateway.CheckTLS(ctx, 0)
		if err != nil || len(rows) != 1 || rows[0].HTTPStatus != http.StatusNoContent || rows[0].ExpiresAt == nil {
			t.Fatalf("HTTPS became unavailable while waiting for renewal: %+v %v", rows, err)
		}
		if !rows[0].ExpiresAt.After(original) {
			return false
		}
		rows, err = gateway.CheckTLS(ctx, threshold)
		return err == nil && len(rows) == 1 && rows[0].TLS == "valid" && rows[0].ExpiresAt != nil && rows[0].ExpiresAt.After(original) && hexDigestPattern.MatchString(rows[0].CertificateSHA256) &&
			rows[0].CertificateSHA256 != originalSHA
	})
}

func makeRenewalStorageReadOnly(t *testing.T, dir string) func() error {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("no existing leaf certificate to protect: %v", err)
	}
	paths := []string{dir}
	for _, entry := range entries {
		paths = append(paths, filepath.Join(dir, entry.Name()))
	}
	original := make(map[string]os.FileMode)
	restore := func() error {
		for _, path := range paths {
			if mode, ok := original[path]; ok {
				if err := os.Chmod(path, mode); err != nil {
					return err
				}
			}
		}
		return nil
	}
	t.Cleanup(func() {
		if err := restore(); err != nil {
			t.Error(err)
		}
	})
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		original[path] = info.Mode().Perm()
		if err := os.Chmod(path, info.Mode().Perm()&^0222); err != nil {
			t.Fatal(err)
		}
	}
	return restore
}

func waitForRenewalDrill(t *testing.T, ctx context.Context, step string, limit time.Duration, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("timeout waiting for %s", step)
		case <-tick.C:
		}
	}
}

func hasCaddyRenewalStorageError(path, domain string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	scan := bufio.NewScanner(file)
	for scan.Scan() {
		var event struct {
			Logger     string `json:"logger"`
			Identifier string `json:"identifier"`
			Message    string `json:"msg"`
			Error      string `json:"error"`
		}
		if json.Unmarshal(scan.Bytes(), &event) != nil || !strings.Contains(event.Error, "permission denied") {
			continue
		}
		if event.Logger == "tls.renew" && event.Identifier == domain ||
			event.Logger == "tls" && event.Message == "job failed" && strings.Contains(event.Error, "["+domain+"]") &&
				strings.Contains(event.Error, "Renew: saving assets:") {
			return true
		}
	}
	return false
}
