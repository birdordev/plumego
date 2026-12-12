package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/fleet"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceFleetInstallReceiptReadbackAfterTLSResponseLoss(t *testing.T) {
	site := newRedfishChainSite(t)
	site.scan(t)
	before := site.readHardware(t)
	stage := site.submit(t, before, "pxe", "/bare-metal/pxe", provider.StageBareMetalPXE)
	site.approve(t, stage.ID, "")
	site.wait(t, stage.ID)

	boot := site.submit(t, site.readHardware(t), "boot", "/bare-metal/power", "power-on-bare-metal")
	media := []byte("fixture approved install image")
	hash := sha256.Sum256(media)
	imageSHA := hex.EncodeToString(hash[:])
	var deployment operations.BareMetalDeployment
	testsupport.DecodeProjectData(t, site.request(t, http.MethodPost, "/bare-metal/deployments", vSphereFixtureBearer, "", "",
		map[string]string{"stage_operation": stage.ID, "boot_operation": boot.ID, "image_sha256": imageSHA, "installer_id": "installer"},
		http.StatusCreated), &deployment)
	site.bmc.drop.Store(true)
	site.approve(t, boot.ID, deployment.ID)
	site.wait(t, boot.ID)

	dir := t.TempDir()
	imagePath, recordPath := filepath.Join(dir, "image"), filepath.Join(dir, "attempt.json")
	if err := os.WriteFile(imagePath, media, 0600); err != nil {
		t.Fatal(err)
	}
	deploymentPath := "/bare-metal/deployments/" + deployment.ID
	var reads, posts atomic.Int32
	faultProxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == redfishChainBase+deploymentPath && reads.Add(1) == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != redfishChainBase+deploymentPath+"/receipt" {
			site.app.ServeHTTP(w, r)
			return
		}
		posts.Add(1)
		recordBytes, err := os.ReadFile(recordPath)
		if err != nil || !json.Valid(recordBytes) {
			t.Errorf("receipt sent before complete attempt was preserved: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		recorder := httptest.NewRecorder()
		site.app.ServeHTTP(recorder, r)
		if recorder.Code != http.StatusOK {
			t.Errorf("install receipt did not commit: HTTP %d %s", recorder.Code, recorder.Body.String())
			w.WriteHeader(recorder.Code)
			return
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("cannot drop committed TLS response: %v", err)
			return
		}
		if err := conn.Close(); err != nil {
			t.Errorf("cannot close interrupted TLS connection: %v", err)
		}
	}))
	defer faultProxy.Close()

	node := fleet.Node{Name: "server-01", Role: "server", Address: "192.168.1.10", SystemID: powerSystem,
		Account: "bmc", OwnershipRevision: before.OwnershipRevision,
		PXE: &fleet.PXE{MAC: "02:00:00:00:00:01", Disk: "/dev/disk/by-id/host-disk", ImageSHA256: imageSHA, Installer: "installer"}}
	plan := fleet.Plan{ID: "lab", Tenant: "tenant", Project: "project", Site: "lab",
		OSID: "ubuntu", OSVersion: "24.04", Nodes: []fleet.Node{node}}
	cloud, err := fleet.NewCloud(plan, faultProxy.URL, redfishChainInstaller, faultProxy.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	var hostProbe fleetInstallHostFixture
	station := fleet.Station{Plan: plan, Remote: &hostProbe}
	attempt, err := station.ConfirmInstallationWithRecord(t.Context(), cloud, node, deployment.ID, imagePath, recordPath)
	var unavailable *projecthttp.StatusError
	if !errors.As(err, &unavailable) || unavailable.Status != http.StatusServiceUnavailable ||
		attempt.State != "pending" || attempt.EvidenceSHA256 == "" || attempt.ReceiptSource != "" ||
		posts.Load() != 1 || reads.Load() != 2 || hostProbe.calls != 1 {
		t.Fatalf("uncertain committed receipt did not produce a recoverable attempt: %+v, %v", attempt, err)
	}
	if err := os.Remove(imagePath); err != nil {
		t.Fatal(err)
	}
	record, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(recordPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("invalid local installation attempt permissions: %v", err)
	}
	tampered := bytes.Replace(record, []byte(attempt.EvidenceSHA256), []byte(strings.Repeat("0", 64)), 1)
	if _, err := cloud.ReconcileInstallation(t.Context(), plan, node, deployment.ID, bytes.NewReader(tampered)); err == nil ||
		reads.Load() != 2 {
		t.Fatal("invalid installation evidence reached the API")
	}
	report, err := cloud.ReconcileInstallation(t.Context(), plan, node, deployment.ID, bytes.NewReader(record))
	if err != nil || report.State != "installed" || report.ReceiptSource != "readback" || report.RecordedAt == nil ||
		report.EvidenceSHA256 != attempt.EvidenceSHA256 || report.StageOperation != stage.ID || report.BootOperation != boot.ID ||
		posts.Load() != 1 || reads.Load() != 3 || hostProbe.calls != 1 {
		t.Fatalf("expected read-only confirmation of the committed install: %+v, %v", report, err)
	}
	var committed operations.BareMetalDeployment
	testsupport.DecodeProjectData(t, site.request(t, http.MethodGet, deploymentPath, redfishChainInstaller, "", "", nil, http.StatusOK), &committed)
	if committed.RecordedAt == nil || !committed.RecordedAt.Equal(*report.RecordedAt) ||
		committed.EvidenceSHA256 != report.EvidenceSHA256 || site.bmc.writes.Load() != 1 || site.bmc.pxeWrites.Load() != 1 {
		t.Fatal("receipt reconciliation changed the recorded installation or repeated a BMC write")
	}
}

type fleetInstallHostFixture struct{ calls int }

func (f *fleetInstallHostFixture) Run(_ context.Context, n fleet.Node, _ string, args []string, _ io.Reader) ([]byte, error) {
	if len(args) != 6 || args[0] != n.SystemID || args[4] != n.PXE.Disk || args[5] != n.PXE.MAC {
		return nil, errors.New("unexpected installation host probe")
	}
	f.calls++
	return []byte("x86_64\n"), nil
}
