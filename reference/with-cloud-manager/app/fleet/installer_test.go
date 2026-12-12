package fleet

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

type installCheckRemote struct{ calls atomic.Int32 }

func (r *installCheckRemote) Run(_ context.Context, n Node, script string, args []string, _ io.Reader) ([]byte, error) {
	if script != hostCheckScript || args[0] != n.SystemID || args[4] != n.PXE.Disk || args[5] != n.PXE.MAC {
		panic("unexpected installer check")
	}
	r.calls.Add(1)
	return []byte("x86_64\n"), nil
}

func TestFleetInstallerReceiptBindsDiskImageAndIdentity(t *testing.T) {
	t.Run("returned receipt", func(t *testing.T) { testFleetInstallerReceipt(t, false) })
	t.Run("lost response", func(t *testing.T) { testFleetInstallerReceipt(t, true) })
}

func testFleetInstallerReceipt(t *testing.T, lost bool) {
	t.Helper()
	plan := testPlan()
	n := plan.Nodes[0]
	image := []byte("approved installation media")
	n.PXE = &PXE{MAC: "02:00:00:00:00:01", Disk: "/dev/disk/by-id/host-disk", ImageSHA256: digest(image), Installer: "installer"}
	plan.Nodes[0] = n
	path := filepath.Join(t.TempDir(), "image")
	attemptPath := filepath.Join(filepath.Dir(path), "attempt.json")
	if err := os.WriteFile(path, image, 0600); err != nil {
		t.Fatal(err)
	}
	var writes atomic.Int32
	var saved atomic.Pointer[operations.BareMetalDeployment]
	frozen := time.Now()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		row := operations.BareMetalDeployment{
			BareMetalDeploymentInput: operations.BareMetalDeploymentInput{StageOperation: "stage", BootOperation: "boot",
				ImageSHA256: n.PXE.ImageSHA256, Installer: n.PXE.Installer},
			ID: "deployment", Account: n.Account, Site: plan.Site, SystemID: n.SystemID, State: "pending",
			CreatedAt: frozen.Add(-time.Minute), ExpiresAt: frozen.Add(time.Hour),
		}
		if installed := saved.Load(); installed != nil {
			row = *installed
		}
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/deployment/receipt"):
			writes.Add(1)
			var receipt operations.BareMetalDeploymentReceipt
			if json.NewDecoder(r.Body).Decode(&receipt) != nil || receipt.SystemID != n.SystemID ||
				receipt.ImageSHA256 != n.PXE.ImageSHA256 || receipt.Result != "installed" {
				http.Error(w, "bad receipt", http.StatusBadRequest)
				return
			}
			row.EvidenceSHA256, row.RecordedAt, row.State = receipt.EvidenceSHA256, &frozen, receipt.Result
			saved.Store(&row)
			if lost {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
		case r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/deployment"):
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"data": row}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	cloud, err := NewCloud(plan, server.URL, "fixture-project-installer-token", server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	remote := &installCheckRemote{}
	station := Station{Plan: plan, Remote: remote}
	if _, err := station.ConfirmInstallation(t.Context(), cloud, n, "deployment", path+".missing"); err == nil ||
		remote.calls.Load() != 0 || writes.Load() != 0 {
		t.Fatal("unapproved media advanced the installation")
	}
	if _, err := station.ConfirmInstallationWithRecord(t.Context(), cloud, n, "deployment", path, path); err == nil || writes.Load() != 0 {
		t.Fatal("failed to prevent submission when the attempt file could not be created")
	}
	answer, err := station.ConfirmInstallationWithRecord(t.Context(), cloud, n, "deployment", path, attemptPath)
	source := "submission"
	if lost {
		source = "readback"
	}
	if err != nil || writes.Load() != 1 || remote.calls.Load() != 2 || answer.State != "installed" ||
		answer.EvidenceSHA256 != digest(answer.Evidence) || answer.ReceiptSource != source || answer.RecordedAt == nil {
		t.Fatalf("installation receipt mismatch: %v %+v", err, answer)
	}
	readback, err := station.ConfirmInstallation(t.Context(), cloud, n, "deployment", path)
	if err != nil || writes.Load() != 1 || readback.ReceiptSource != "readback" || !readback.RecordedAt.Equal(*answer.RecordedAt) {
		t.Fatalf("confirmation of an already installed deployment should not resubmit: %+v, %v", readback, err)
	}
}
