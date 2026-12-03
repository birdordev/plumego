package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

func TestVerifyBareMetalReclaimEvidence(t *testing.T) {
	const token = "fixture-archive-viewer"
	const systemID = "02aafe35-a9d6-48aa-bd41-74c7bbf523e3"
	const path = "/v1/tenants/tenant/projects/project/bare-metal/reclaims/reclaim-1"
	dir := t.TempDir()
	evidence := []byte("sanitization report for reclaim-1")
	isolation := []byte("management network isolation report for reclaim-1")
	writeReleaseFixture(t, dir, "erase.log", evidence)
	writeReleaseFixture(t, dir, "isolation.log", isolation)
	writeReleaseFixture(t, dir, "modified.log", []byte("changed"))
	writeReleaseFixture(t, dir, "empty.log", nil)
	large := writeReleaseFixture(t, dir, "large.log", evidence)
	if err := os.Truncate(large, maxReleaseArtifact+1); err != nil {
		t.Fatal(err)
	}
	outside := writeReleaseFixture(t, t.TempDir(), "outside.log", evidence)
	escapeErr := os.Symlink(outside, filepath.Join(dir, "outside.log"))
	verifiedAt := time.Now().UTC()
	reclaim := operations.BareMetalReclaim{
		ID: "reclaim-1", State: "verified", VerifiedAt: &verifiedAt, EvidenceSHA256: releaseSHA256(evidence),
		BareMetalReclaimInput: operations.BareMetalReclaimInput{SystemID: systemID, Account: "bmc", Site: "lab"},
	}
	recovered := reclaim
	recovered.State = "consumed"
	recovered.Recovery = &operations.BareMetalReclaimRecovery{
		ID: "recovery-1", State: "verified", EvidenceSHA256: reclaim.EvidenceSHA256, IsolationSHA256: releaseSHA256(isolation),
	}
	pending := reclaim
	pending.State = "claimed"
	stale := reclaim
	stale.CredentialStale = true
	interrupted := reclaim
	interrupted.EvidenceStale = true
	wrongReclaim := reclaim
	wrongReclaim.ID = "reclaim-2"
	mismatched := recovered
	recovery := *recovered.Recovery
	recovery.EvidenceSHA256 = strings.Repeat("a", 64)
	mismatched.Recovery = &recovery
	for _, test := range []struct {
		name, system, evidence, isolation string
		reclaim                           operations.BareMetalReclaim
		status                            int
		wantError                         string
	}{
		{name: "verified", system: systemID, evidence: "erase.log", reclaim: reclaim},
		{name: "consumed recovery", system: systemID, evidence: "erase.log", isolation: "isolation.log", reclaim: recovered},
		{name: "wrong system", system: "wrong", evidence: "erase.log", reclaim: reclaim, wantError: "does not confirm"},
		{name: "wrong reclaim", system: systemID, evidence: "erase.log", reclaim: wrongReclaim, wantError: "does not confirm"},
		{name: "unverified", system: systemID, evidence: "erase.log", reclaim: pending, wantError: "does not confirm"},
		{name: "stale credential", system: systemID, evidence: "erase.log", reclaim: stale, wantError: "does not confirm"},
		{name: "interrupted offline evidence", system: systemID, evidence: "erase.log", reclaim: interrupted, wantError: "does not confirm"},
		{name: "changed evidence", system: systemID, evidence: "modified.log", reclaim: reclaim, wantError: "does not match"},
		{name: "empty evidence", system: systemID, evidence: "empty.log", reclaim: reclaim, wantError: "does not match"},
		{name: "oversized evidence", system: systemID, evidence: "large.log", reclaim: reclaim, wantError: "does not match"},
		{name: "missing isolation", system: systemID, evidence: "erase.log", reclaim: recovered, wantError: "invalid reclaim evidence"},
		{name: "changed isolation", system: systemID, evidence: "erase.log", isolation: "modified.log", reclaim: recovered, wantError: "isolation file"},
		{name: "unbound recovery", system: systemID, evidence: "erase.log", isolation: "isolation.log", reclaim: mismatched, wantError: "recovery evidence"},
		{name: "unexpected isolation", system: systemID, evidence: "erase.log", isolation: "isolation.log", reclaim: reclaim, wantError: "no verified isolation"},
		{name: "traversal", system: systemID, evidence: "../erase.log", reclaim: reclaim, wantError: "invalid reclaim evidence"},
		{name: "symlink escape", system: systemID, evidence: "outside.log", reclaim: reclaim, wantError: "does not match"},
		{name: "forbidden", system: systemID, evidence: "erase.log", status: http.StatusForbidden, wantError: "HTTP 403"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.evidence == "outside.log" && escapeErr != nil {
				t.Skip("symlinks are unavailable")
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || req.URL.Path != path || req.Header.Get("Authorization") != "Bearer "+token {
					t.Error("unexpected receipt request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if test.status != 0 {
					http.Error(w, "private response", test.status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"data": test.reclaim})
			}))
			defer server.Close()
			var output bytes.Buffer
			args := []string{"verify-reclaim-evidence", "tenant", "project", "reclaim-1", "--system-id", test.system,
				"--artifacts", dir, "--evidence", test.evidence}
			if test.isolation != "" {
				args = append(args, "--isolation", test.isolation)
			}
			err := RunOperationsClient(t.Context(), args, server.URL, token, nil, &output, server.Client().Transport)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) || strings.Contains(err.Error(), "private response") || output.Len() != 0 {
					t.Fatalf("unexpected verification output: %s %v", output.String(), err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var report reclaimEvidenceReport
			if err := json.Unmarshal(output.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Version != 1 || report.Tenant != "tenant" || report.Project != "project" ||
				report.Reclaim.SystemID != systemID || report.Reclaim.ID != reclaim.ID ||
				report.Evidence != (releaseArtifact{Path: "erase.log", SHA256: reclaim.EvidenceSHA256}) ||
				(report.Isolation != nil) != (test.isolation != "") ||
				report.Isolation != nil && *report.Isolation != (releaseArtifact{Path: "isolation.log", SHA256: recovery.IsolationSHA256}) {
				t.Fatalf("unexpected verification report: %+v", report)
			}
		})
	}
}
