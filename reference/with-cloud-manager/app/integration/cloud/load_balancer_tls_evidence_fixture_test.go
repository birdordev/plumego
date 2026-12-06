package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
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
	var output bytes.Buffer
	if err := cloud.RunLoadBalancerTLSEvidence(t.Context(), operations.NewStore(db), target, adminToken, profilesPath, op.ID, &output, transport); err != nil {
		t.Fatalf("evidence collection did not complete: %v, %s", err, output.Bytes())
	}
	var report operations.LoadBalancerTLSEvidenceReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if op.LoadBalancerTLSPolicyIntent == nil {
		t.Fatal("terminal operation did not include TLS policy intent")
	}
	change := op.LoadBalancerTLSPolicyIntent.Change(op.AssetID)
	if !report.Passed || report.ObservedPolicy == nil || *report.ObservedPolicy != change.Policy || report.ProviderAPIVersion != change.APIVersion() ||
		report.Intent.Change(op.AssetID) != change || report.Intent.OwnershipRevision != 1 || report.Intent.CredentialRevision != 1 ||
		!report.Lifecycle.Valid(op.ID) || report.StartedAt.Before(report.Lifecycle.Complete.RecordedAt) || report.CheckedAt.Before(report.StartedAt) {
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
	for _, secret := range []string{adminToken, profilePath, ref, fixtureLaunchSession, fixtureHuaweiIAM} {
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
	err := cloud.RunLoadBalancerTLSEvidence(t.Context(), operations.NewStore(db), target, adminToken, profilesPath, op.ID, &output, guarded)
	if err == nil || !revoked || continued || output.Len() != 0 {
		t.Fatalf("revoke during TLS collection: revoked=%t continued=%t output=%d err=%v", revoked, continued, output.Len(), err)
	}
}
