package localruntime

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveWebsiteCertificateCollector(t *testing.T) {
	caddy := os.Getenv("CMP_TEST_DELIVERY_CADDY")
	if caddy == "" {
		t.Skip("CMP_TEST_DELIVERY_CADDY is unset")
	}
	ctx := t.Context()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	var upstreamStatus atomic.Int32
	upstreamStatus.Store(http.StatusNoContent)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(int(upstreamStatus.Load()))
	}))
	defer server.Close()
	bundle, err := delivery.PrepareCompose(delivery.Application{
		Name: "certificate-fixture", Version: "v1", Template: "web",
		Image: "nginx@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/readyz",
	}, delivery.ComposeTarget{
		Binary: "/usr/bin/docker", Socket: "/var/run/docker.sock", EngineID: "fixture",
		Port: server.Listener.Addr().(*net.TCPAddr).Port,
	}, root)
	if err != nil {
		t.Fatal(err)
	}
	path, profile := retirementCaddy(t, ctx, root, caddy, filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"))
	gateway, err := delivery.LoadGateway(path)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := gateway.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ready, wrote, err := gateway.Execute(ctx, intent, true, func(context.Context) error { return nil }); !ready || !wrote || err != nil {
		t.Fatal("Caddy did not load the fixture website")
	}
	tokenFile := filepath.Join(root, "token")
	if err := os.WriteFile(tokenFile, []byte("fixture-bearer"), 0600); err != nil {
		t.Fatal(err)
	}
	reports := make(chan WebsiteCertificateReport, 4)
	central := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/site/website-certificates" || r.Header.Get("Authorization") != "Bearer fixture-bearer" {
			w.WriteHeader(http.StatusForbidden)
			t.Error("collector did not publish through the bound connector")
			return
		}
		var report WebsiteCertificateReport
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil || !report.valid(time.Now()) {
			w.WriteHeader(http.StatusBadRequest)
			t.Errorf("collector sent an invalid observation: %v", err)
			return
		}
		reports <- report
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"data":{"recorded":true}}`)); err != nil {
			t.Error(err)
		}
	}))
	defer central.Close()
	endpoint, err := url.Parse(central.URL)
	if err != nil {
		t.Fatal(err)
	}
	agent := agent{config: collectorConfig{TokenFile: tokenFile}, target: endpoint.JoinPath("site"), transport: central.Client().Transport}
	source := websiteCertificateSource{Name: "ingress", Profile: path}
	check := func(wantErr bool) WebsiteCertificateReport {
		t.Helper()
		if err := agent.publishWebsiteCertificates(ctx, source); (err != nil) != wantErr {
			t.Fatalf("unexpected certificate collector result: %v", err)
		}
		select {
		case report := <-reports:
			return report
		default:
			t.Fatal("collector did not publish its certificate report")
			return WebsiteCertificateReport{}
		}
	}
	first := check(false)
	if !*first.Available || first.Gateway != profile.Name || first.Version != profile.Version || len(first.Sites) != 1 ||
		first.Sites[0].TLS != "valid" || first.Sites[0].HTTPStatus != http.StatusNoContent {
		t.Fatalf("unexpected real certificate report: %+v", first)
	}
	upstreamStatus.Store(http.StatusBadGateway)
	httpFailure := check(true)
	if !*httpFailure.Available || httpFailure.Sites[0].TLS != "valid" || httpFailure.Sites[0].HTTPStatus != http.StatusBadGateway ||
		httpFailure.Sites[0].CertificateSHA256 != first.Sites[0].CertificateSHA256 {
		t.Fatalf("HTTP readiness failure changed TLS evidence: %+v", httpFailure)
	}
	profile.TLSPort = retirementFixturePort(t)
	retirementFixtureJSON(t, path, profile)
	tlsFailure := check(true)
	if !*tlsFailure.Available || len(tlsFailure.Sites) != 1 || tlsFailure.Sites[0].TLS != "unavailable" ||
		tlsFailure.Sites[0].CertificateSHA256 != "" {
		t.Fatalf("TLS failure was not published as unavailable: %+v", tlsFailure)
	}
	source.Profile = filepath.Join(root, "missing.json")
	unavailable := check(true)
	if *unavailable.Available || len(unavailable.Sites) != 0 {
		t.Fatalf("collector failure appeared to complete the site's checks: %+v", unavailable)
	}
}
