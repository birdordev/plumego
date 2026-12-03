package kvmtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

const fixtureFenceBMC = "c750f673-e41b-4dc6-8463-a3eb257322b4"

type hostFenceArchive struct {
	t                 *testing.T
	db                *sql.DB
	dir               string
	from              time.Time
	isolationRevision int64
}

func newHostFenceArchive(t *testing.T, db *sql.DB) *hostFenceArchive {
	a := &hostFenceArchive{t: t, db: db, dir: t.TempDir()}
	a.from = a.now()
	return a
}

func (a *hostFenceArchive) now() time.Time {
	a.t.Helper()
	var now time.Time
	if err := a.db.QueryRowContext(a.t.Context(), "SELECT clock_timestamp()").Scan(&now); err != nil {
		a.t.Fatal(err)
	}
	return now.UTC()
}

func (a *hostFenceArchive) encode(value any) []byte {
	a.t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		a.t.Fatal(err)
	}
	return raw
}

func (a *hostFenceArchive) write(name string, raw []byte) string {
	a.t.Helper()
	path := filepath.Join(a.dir, name)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		a.t.Fatal(err)
	}
	return path
}

func hostFenceDigest(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (a *hostFenceArchive) record(name string, raw []byte) map[string]string {
	a.t.Helper()
	a.write(name, raw)
	return map[string]string{"path": name, "sha256": hostFenceDigest(raw)}
}

func (a *hostFenceArchive) isolate(host kvm.Host) map[string]string {
	a.t.Helper()
	now := a.now()
	a.isolationRevision = host.Revision + 1
	return a.record("isolation.json", a.encode(map[string]any{
		"version": 1, "site": host.Site, "host": host.ID, "host_uuid": host.UUID, "generation": host.Generation,
		"bmc_system_uuid": fixtureFenceBMC, "powered_off": true, "off_at": now,
		"power_raw": a.record("bmc.json", []byte(`{"PowerState":"Off"}`)),
		"networks": []map[string]any{{"network": "app", "blocked": true, "observed_at": now,
			"raw": a.record("network.log", []byte("site test fixture: app link isolated"))}},
	}))
}

func (a *hostFenceArchive) inspect(host kvm.Host) map[string]string {
	a.t.Helper()
	return a.record("inspection.json", a.encode(map[string]any{
		"version": 1, "site": host.Site, "host": host.ID, "host_uuid": host.UUID, "generation": host.Generation,
		"replacement_agent": "replacement-agent", "inspected_at": a.now(), "old_guests_cleared": true,
		"raw": a.record("inspection.log", []byte("site test fixture: prior guests absent")),
	}))
}

func (a *hostFenceArchive) agentProbe(name, agent string, request kvm.Report, response *httptest.ResponseRecorder) map[string]any {
	a.t.Helper()
	raw := a.encode(map[string]any{"agent": agent, "request": request, "status": response.Code,
		"response": json.RawMessage(response.Body.Bytes())})
	return map[string]any{"agent": agent, "request_uuid": request.UUID, "generation": request.Generation,
		"status": response.Code, "observed_at": a.now(), "raw": a.record(name, raw)}
}

func (a *hostFenceArchive) verify(api http.Handler, approval int64, isolation, inspection map[string]string, old, wrong, replacement map[string]any) {
	a.t.Helper()
	build := strings.Repeat("d", 40)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, build)
		api.ServeHTTP(w, r)
	}))
	defer server.Close()

	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		a.t.Fatal(err)
	}
	policy := a.encode(map[string]any{
		"version": 1, "tenant": "lab", "project": "compute", "site": "site-a", "host": "host-one", "host_uuid": fixtureKVMUUID,
		"api_base": server.URL, "api_revision": build, "reviewer_public_key": hex.EncodeToString(public),
		"from": a.from, "until": a.now(), "fence_generation": 2, "bmc_system_uuid": fixtureFenceBMC,
		"old_agent": "host-one-agent", "replacement_agent": "replacement-agent", "isolated_networks": []string{"app"},
	})
	trace := a.encode(map[string]any{
		"version": 1, "site": "site-a", "host": "host-one", "host_uuid": fixtureKVMUUID,
		"old_agent": old, "wrong_host": wrong, "replacement_agent": replacement,
	})
	payload := a.encode(map[string]any{
		"version": 1, "policy_sha256": hostFenceDigest(policy), "fence_revision": a.isolationRevision, "rejoin_revision": approval,
		"isolation": isolation, "rejoin": inspection, "agent_transition": a.record("agent-transition.json", trace),
		"rollback": a.record("rollback.log", []byte("site test fixture: rollback plan rehearsed")),
	})
	args := []string{"verify-host-fence-release", "lab", "compute",
		"--policy", a.write("policy.json", policy), "--artifacts", a.dir,
		"--signature", a.write("evidence.sig", ed25519.Sign(private, payload))}
	var output bytes.Buffer
	if err := commands.RunOperationsClient(a.t.Context(), args, server.URL, fixtureKVMOperator, bytes.NewReader(payload), &output, server.Client().Transport); err != nil {
		a.t.Fatal(err)
	}
	var report struct {
		Host     kvm.Host `json:"host"`
		Evidence string   `json:"evidence_sha256"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		a.t.Fatal(err)
	}
	if report.Host.Agent != "replacement-agent" || report.Host.Generation != 3 || report.Evidence != hostFenceDigest(payload) {
		a.t.Fatalf("unexpected KVM host fence verification: %+v", report)
	}
}
