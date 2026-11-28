package cloudtest

import (
	"debug/buildinfo"
	"net/http"
	"os"
	"runtime"
	"testing"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

func TestAcceptancePriorityCloudWorkerRevision(t *testing.T) {
	binary := os.Getenv("CLOUD_MANAGER_TEST_WORKER_REVISION_BINARY")
	if binary == "" {
		t.Skip("provide a clean Linux cloud-manager build for the Worker revision test")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Worker revision test requires Linux certificate-file trust")
	}
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	var revision string
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" {
			revision = setting.Value
		}
	}
	if !models.ValidBuildRevision(revision) {
		t.Fatal("candidate does not have a Git revision")
	}
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			primary, _, _ := newPITRClusters(t)
			db := primary.start(t)
			rolloutMigrate(t, binary, primary.dsn())
			fixture := target.fixture()
			seedPowerDrillData(t, db, fixture, target.parked)
			api := startRolloutAPI(t, binary, primary.dsn(), rolloutAddress(t))
			api.waitProbe(t, "/readyz", http.StatusOK)
			start := rolloutWorkerProcesses(t, primary.dsn(), pitrWorkerProfile(t, fixture), fixture, target.hosts)
			stop := start(binary, "dispatch")
			defer stop()
			op := submitWorkerLossPower(t, api, target, target.instance, "worker-revision")
			waitPITRDone(t, db, op.ID)
			page := decodeRollout[operations.EventPage](t, api, http.MethodGet, rolloutOperations+"/"+op.ID+"/events", "", nil, http.StatusOK)
			applying := 0
			for _, event := range page.Events {
				if event.Status == "applying" {
					applying++
					if event.DispatchWorkerRevision != revision {
						t.Fatalf("worker revision %q does not match candidate %q", event.DispatchWorkerRevision, revision)
					}
				} else if event.DispatchWorkerRevision != "" {
					t.Fatalf("unexpected revision on %s event", event.Status)
				}
			}
			if len(page.Events) == 0 || page.HasMore || page.Events[len(page.Events)-1].Status != "succeeded" ||
				applying != 1 || fixture.writes.Load() != 1 {
				t.Fatalf("invalid dispatch evidence: events=%+v writes=%d", page, fixture.writes.Load())
			}
		})
	}
}
