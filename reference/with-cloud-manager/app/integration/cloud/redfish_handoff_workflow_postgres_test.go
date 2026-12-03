package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

const redfishChainBuild = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const redfishChainReviewer = "fixture-redfish-chain-reviewer-token"
const redfishChainInstaller = "fixture-redfish-chain-installer-token"
const redfishChainBase = "/v1/tenants/tenant/projects/project"
const redfishChainProfileRef = "fixture/redfish-chain"

type redfishChainSite struct {
	db     *sql.DB
	app    http.Handler
	api    *httptest.Server
	bmc    *redfishPowerFixture
	dir    string
	reader string
	writer string
}

type redfishChainStep struct {
	operation operations.Operation
	before    cloud.RedfishHardwareEvidence
	after     cloud.RedfishHardwareEvidence
}

type redfishChainRecovery int

const (
	redfishChainWithoutRecovery redfishChainRecovery = iota
	redfishChainCredentialRecovery
	redfishChainOfflineRecovery
)

func TestAcceptanceRedfishSignedHandoffWorkflow(t *testing.T) {
	t.Run("same-generation", func(t *testing.T) { runRedfishSignedHandoffWorkflow(t, redfishChainWithoutRecovery) })
	t.Run("recovered-generation", func(t *testing.T) { runRedfishSignedHandoffWorkflow(t, redfishChainCredentialRecovery) })
	t.Run("recovered-offline-evidence", func(t *testing.T) { runRedfishSignedHandoffWorkflow(t, redfishChainOfflineRecovery) })
}

func runRedfishSignedHandoffWorkflow(t *testing.T, recovery redfishChainRecovery) {
	t.Helper()
	site := newRedfishChainSite(t)
	site.redfishGrant(t, "share")
	site.scan(t)
	from := time.Now().UTC().Add(-time.Second)
	stage := redfishChainStep{before: site.readHardware(t)}
	stage.operation = site.submit(t, stage.before, "pxe", "/bare-metal/pxe", provider.StageBareMetalPXE)
	site.approve(t, stage.operation.ID, "")
	site.wait(t, stage.operation.ID)
	stage.after = site.readHardware(t)

	boot := redfishChainStep{before: site.readHardware(t)}
	boot.operation = site.submit(t, boot.before, "boot", "/bare-metal/power", "power-on-bare-metal")
	image := strings.Repeat("b", 64)
	var deployment operations.BareMetalDeployment
	testsupport.DecodeProjectData(t, site.request(t, http.MethodPost, "/bare-metal/deployments", vSphereFixtureBearer, "", "",
		map[string]string{"stage_operation": stage.operation.ID, "boot_operation": boot.operation.ID,
			"image_sha256": image, "installer_id": "installer"}, http.StatusCreated), &deployment)
	site.bmc.drop.Store(true)
	site.approve(t, boot.operation.ID, deployment.ID)
	site.wait(t, boot.operation.ID)
	boot.after = site.readHardware(t)
	installation := writeRedfishChainArtifact(t, site.dir, "installation.log", []byte("fixture installer observed the approved image"))
	site.request(t, http.MethodPost, "/bare-metal/deployments/"+deployment.ID+"/receipt", redfishChainInstaller, "", "",
		map[string]string{"system_id": powerSystem, "image_sha256": image, "result": "installed", "evidence_sha256": installation["sha256"]}, http.StatusOK)

	shutdown := redfishChainStep{before: site.readHardware(t)}
	shutdown.operation = site.submit(t, shutdown.before, "shutdown", "/bare-metal/power", "shutdown-bare-metal")
	site.approve(t, shutdown.operation.ID, "")
	site.wait(t, shutdown.operation.ID)
	shutdown.after = site.readHardware(t)
	if site.bmc.writes.Load() != 2 || site.bmc.pxeWrites.Load() != 1 {
		t.Fatalf("unexpected Redfish writes: power=%d PXE=%d", site.bmc.writes.Load(), site.bmc.pxeWrites.Load())
	}

	reclaim := site.reclaimAndTransfer(t, shutdown.after.OwnershipRevision, recovery)
	until := time.Now().UTC()
	policy, selection := site.handoffArtifacts(t, from, until, [3]redfishChainStep{stage, boot, shutdown}, deployment, installation, reclaim)
	signed := site.prepareHandoff(t, policy, selection)
	site.verifyHandoff(t, policy, signed, reclaim.receipt, true)
	if recovery == redfishChainCredentialRecovery {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
			"/v1/tenants/tenant/projects/other/bare-metal/deployments/"+deployment.ID, nil)
		request.Header.Set("Authorization", "Bearer "+vSphereFixtureBearer)
		response := httptest.NewRecorder()
		site.app.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Fatalf("destination obtained the prior project's deployment receipt: HTTP %d", response.Code)
		}
		pitrExec(t, site.db, `UPDATE cmp_bare_metal_reclaims SET requested_credential_revision=NULL WHERE reclaim_id=$1`, reclaim.receipt.ID)
		site.verifyHandoff(t, policy, signed, reclaim.receipt, false)
		pitrExec(t, site.db, `UPDATE cmp_bare_metal_reclaims SET requested_credential_revision=$2 WHERE reclaim_id=$1`,
			reclaim.receipt.ID, shutdown.after.CredentialRevision)
	}

	account := site.request(t, http.MethodGet, "/cloud-accounts/bmc", vSphereFixtureBearer, "", "", nil, http.StatusOK)
	site.request(t, http.MethodPatch, "/cloud-accounts/bmc", vSphereFixtureBearer, account.Header().Get("ETag"), "",
		map[string]string{"action": "disable-bare-metal-power"}, http.StatusOK)
	site.verifyHandoff(t, policy, signed, reclaim.receipt, false)
}

func newRedfishChainSite(t *testing.T) *redfishChainSite {
	t.Helper()
	f := prepareRedfishChainSite(t)
	worker, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- operations.NewStore(f.db).WithDispatchRevision(redfishChainBuild).RunWorker(worker,
			func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
				return cloud.ConnectOperator(ctx, binding, f.writer)
			})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Redfish worker did not stop")
		}
	})
	return f
}

func prepareRedfishChainSite(t *testing.T) *redfishChainSite {
	t.Helper()
	f := &redfishChainSite{db: dbtest.Open(t), bmc: &redfishPowerFixture{}, dir: t.TempDir()}
	seedInventoryProviderProject(t, f.db)
	seedRedfishChainPrincipals(t, f.db)
	api, err := routers.NewAPI(f.db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.app = api
	f.api = httptest.NewTLSServer(f.app)
	t.Cleanup(f.api.Close)
	bmc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.bmc.serve(t, w, r)
	}))
	t.Cleanup(bmc.Close)
	profile := cloud.RedfishProfile{Ref: redfishChainProfileRef, CredentialRevision: 2, Config: redfish.Config{
		Endpoint: bmc.URL, Site: "lab", UUID: powerBMC, User: "user", Password: "fake-password",
		CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: bmc.Certificate().Raw})), AllowPower: true, AllowPXE: true,
	}}
	f.writer = writeRedfishChainProfile(t, "writer.json", profile)
	profile.User, profile.AllowPower, profile.AllowPXE = "reader", false, false
	f.reader = writeRedfishChainProfile(t, "reader.json", profile)
	f.request(t, http.MethodPost, "/cloud-accounts", vSphereFixtureBearer, "", "",
		map[string]string{"id": "bmc", "provider": "redfish", "credential_ref": redfishChainProfileRef}, http.StatusCreated)
	if err := cloud.RunRedfish(t.Context(), f.db, []string{"verify-redfish", "tenant", "bmc"}, f.reader, nil); err != nil {
		t.Fatal(err)
	}
	account := f.request(t, http.MethodGet, "/cloud-accounts/bmc", vSphereFixtureBearer, "", "", nil, http.StatusOK)
	var enabled identity.Account
	testsupport.DecodeProjectData(t, f.request(t, http.MethodPatch, "/cloud-accounts/bmc", vSphereFixtureBearer, account.Header().Get("ETag"), "",
		map[string]string{"action": "enable-bare-metal-power"}, http.StatusOK), &enabled)
	f.setProfileRevision(t, enabled.Revision)
	f.scan(t)
	return f
}

func (f *redfishChainSite) setProfileRevision(t *testing.T, revision int64) {
	t.Helper()
	for _, path := range []string{f.reader, f.writer} {
		var profile cloud.RedfishProfile
		if err := cloud.LoadPrivateProfile(path, &profile); err != nil {
			t.Fatal(err)
		}
		profile.CredentialRevision = revision
		saveWorkloadProfile(t, path, profile)
	}
}

func seedRedfishChainPrincipals(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','reviewer','service','fixture','reviewer'),('tenant','installer','service','fixture','installer');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('tenant','project','reviewer','approver'),('tenant','project','installer','viewer')`); err != nil {
		t.Fatal(err)
	}
	for id, token := range map[string]string{"reviewer": redfishChainReviewer, "installer": redfishChainInstaller} {
		digest := sha256.Sum256([]byte(token))
		if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_service_tokens(tenant_id,principal_id,token_hash,expires_at)
			VALUES ('tenant',$1,$2,now()+interval '10 minutes')`, id, digest[:]); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *redfishChainSite) request(t *testing.T, method, path, token, revision, key string, data any, status int) *httptest.ResponseRecorder {
	t.Helper()
	var body []byte
	if data != nil {
		body = marshalReclaimReleaseJSON(t, data)
	}
	r := httptest.NewRequestWithContext(t.Context(), method, redfishChainBase+path, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	if data != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if revision != "" {
		r.Header.Set("If-Match", revision)
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, r)
	if w.Code != status || strings.Contains(w.Body.String(), "fake-password") {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w
}

func (f *redfishChainSite) scan(t *testing.T) {
	t.Helper()
	if err := cloud.RunRedfish(t.Context(), f.db, []string{"scan-redfish", "tenant", "bmc", "lab", "bare-metal"}, f.reader, nil); err != nil {
		t.Fatal(err)
	}
}

func (f *redfishChainSite) readHardware(t *testing.T) cloud.RedfishHardwareEvidence {
	t.Helper()
	var output bytes.Buffer
	err := cloud.RunRedfishHardwareEvidence(t.Context(), inventory.NewStore(f.db), []string{"tenant", "project", "bmc", "lab", powerSystem},
		vSphereFixtureBearer, f.reader, &output)
	if err != nil {
		t.Fatal(err)
	}
	var report cloud.RedfishHardwareEvidence
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	// Go 测试二进制不带发布构建身份，夹具为同一候选版本提供标识。
	report.BuildRevision = redfishChainBuild
	return report
}

func (f *redfishChainSite) submit(t *testing.T, before cloud.RedfishHardwareEvidence, key, route, action string) operations.Operation {
	t.Helper()
	var op operations.Operation
	testsupport.DecodeProjectData(t, f.request(t, http.MethodPost, route, vSphereFixtureBearer,
		strconv.Quote(strconv.FormatInt(before.OwnershipRevision, 10)), key,
		map[string]string{"account": "bmc", "region": "lab", "asset_id": powerSystem, "action": action}, http.StatusAccepted), &op)
	return op
}

func (f *redfishChainSite) approve(t *testing.T, operation, deployment string) {
	t.Helper()
	p := map[string]string{"decision": "approve"}
	if deployment != "" {
		p["deployment_id"] = deployment
	}
	f.request(t, http.MethodPost, "/operations/"+operation+"/approval", redfishChainReviewer, "", "", p, http.StatusOK)
}

func (f *redfishChainSite) wait(t *testing.T, id string) {
	t.Helper()
	waitFixturePower(t, f.db, operations.NewStore(f.db), identity.Scope{Tenant: "tenant", Project: "project"}, vSphereFixtureBearer, id, "succeeded", true)
}

func (f *redfishChainSite) command(t *testing.T, args []string, input []byte, output *bytes.Buffer) error {
	t.Helper()
	transport := inventorySampleTransport(func(req *http.Request) (*http.Response, error) {
		res, err := f.api.Client().Transport.RoundTrip(req)
		if res != nil {
			res.Header.Set(models.BuildRevisionHeader, redfishChainBuild)
		}
		return res, err
	})
	return commands.RunOperationsClient(t.Context(), args, f.api.URL, vSphereFixtureBearer, bytes.NewReader(input), output, transport)
}
