package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

type tlsEvidenceWire func(*http.Request) (*http.Response, error)

func (wire tlsEvidenceWire) RoundTrip(r *http.Request) (*http.Response, error) { return wire(r) }

func verifyFixtureLoadBalancerTLSEvidence(t *testing.T, db *sql.DB, op operations.Operation, profile publiccloud.Config, transport http.RoundTripper, revoke bool) {
	t.Helper()
	const (
		adminToken = "fixture-private-tls-evidence-token"
		ref        = "fixture/snapshot-delete"
	)
	digest := sha256.Sum256([]byte(adminToken))
	pitrExec(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
      VALUES ('tenant','tls-evidence','service','fixture','tls-evidence');
    INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('tenant','project','tls-evidence','admin')`)
	pitrExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
      VALUES ($1,'tenant','tls-evidence',now()+interval '10 minutes')`, digest[:])
	dir := t.TempDir()
	write := func(name string, value any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	profilePath := write("profile.json", cloud.PublicCloudProfile{Ref: ref, CredentialRevision: 1, Config: profile})
	profilesPath := write("profiles.json", map[string]string{ref: profilePath})
	target := identity.Scope{Tenant: "tenant", Project: "project"}
	if op.LoadBalancerTLSPolicyIntent == nil {
		t.Fatal("terminal operation did not include TLS policy intent")
	}
	traffic := newFixtureLoadBalancerTraffic(t, target, op)
	source := cloud.LoadBalancerTLSEvidenceSource{ProfilesPath: profilesPath, TrafficProfilePath: write("traffic.json", traffic), Transport: transport}
	var output bytes.Buffer
	if err := cloud.RunLoadBalancerTLSEvidence(t.Context(), operations.NewStore(db), target, adminToken, op.ID, source, &output); err != nil {
		t.Fatalf("evidence collection did not complete: %v, %s", err, output.Bytes())
	}
	var report operations.LoadBalancerTLSEvidenceReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	change := op.LoadBalancerTLSPolicyIntent.Change(op.AssetID)
	if !report.Passed || report.ObservedPolicy == nil || *report.ObservedPolicy != change.Policy || report.ProviderAPIVersion != change.APIVersion() ||
		report.Intent.Change(op.AssetID) != change || report.Intent.OwnershipRevision != 1 || report.Intent.CredentialRevision != 1 ||
		!report.Lifecycle.Valid(op.ID) || report.StartedAt.Before(report.Lifecycle.Complete.RecordedAt) || report.CheckedAt.Before(report.StartedAt) ||
		report.Traffic == nil || !report.Traffic.Matches(traffic.Plan) {
		t.Fatalf("incomplete provider TLS readback: %+v", report)
	}
	if op.ProviderRequestID == "" {
		if report.ReceiptSHA256 != "" {
			t.Fatal("receipt-free operation gained a digest")
		}
	} else {
		digest := sha256.Sum256([]byte(op.ProviderRequestID))
		if report.ReceiptSHA256 != hex.EncodeToString(digest[:]) || strings.Contains(output.String(), op.ProviderRequestID) {
			t.Fatal("evidence did not safely bind the provider receipt")
		}
	}
	for _, secret := range []string{adminToken, profilePath, ref, fixtureLaunchSession, fixtureHuaweiIAM, "fixture-ready-marker", "BEGIN CERTIFICATE"} {
		if strings.Contains(output.String(), secret) {
			t.Fatal("TLS evidence included private inputs")
		}
	}
	if !revoke {
		return
	}
	if report.Provider != provider.TencentCVM {
		t.Fatal("revocation fixture requires a Tencent config read after the instance lookup")
	}
	var revoked, continued bool
	guarded := tlsEvidenceWire(func(r *http.Request) (*http.Response, error) {
		if revoked {
			continued = true
		}
		response, err := transport.RoundTrip(r)
		if r.Header.Get("X-TC-Action") == "DescribeLoadBalancers" && err == nil {
			_, changeErr := db.ExecContext(r.Context(), `UPDATE cmp_memberships SET active=false,revision=revision+1
                WHERE tenant_id='tenant' AND project_id='project' AND principal_id='tls-evidence'`)
			if changeErr != nil {
				t.Error(changeErr)
			}
			revoked = changeErr == nil
		}
		return response, err
	})
	output.Reset()
	source.Transport = guarded
	err := cloud.RunLoadBalancerTLSEvidence(t.Context(), operations.NewStore(db), target, adminToken, op.ID, source, &output)
	if err == nil || !revoked || continued || output.Len() != 0 {
		t.Fatalf("revoke during TLS collection: revoked=%t continued=%t output=%d err=%v", revoked, continued, output.Len(), err)
	}
}

func newFixtureLoadBalancerTraffic(t *testing.T, project identity.Scope, op operations.Operation) cloud.LoadBalancerTLSTrafficProfile {
	t.Helper()
	const responseMarker = "fixture-ready-marker"
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/readyz" || r.TLS == nil || r.TLS.ServerName != "example.com" {
			t.Error("traffic probe did not use the bound HTTPS route")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, responseMarker)
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	server.StartTLS()
	t.Cleanup(server.Close)
	peer := server.Certificate()
	key := sha256.Sum256(peer.RawSubjectPublicKeyInfo)
	body := sha256.Sum256([]byte(responseMarker))
	return cloud.LoadBalancerTLSTrafficProfile{Tenant: project.Tenant, Project: project.Project, Operation: op.ID, AssetID: op.AssetID,
		ListenerID: op.LoadBalancerTLSPolicyIntent.ListenerID, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: peer.Raw})),
		Plan: operations.LoadBalancerTLSTrafficPlan{Endpoint: netip.MustParseAddrPort(server.Listener.Addr().String()), ServerName: "example.com",
			Versions: []string{"TLS1.2", "TLS1.3"}, LeafSPKISHA256: hex.EncodeToString(key[:]),
			HTTPS: &operations.LoadBalancerTLSHTTPSCheck{Path: "/readyz", Status: http.StatusOK, BodySHA256: hex.EncodeToString(body[:])}}}
}
