package localruntime

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveNativeProjectJournal(t *testing.T) {
	if os.Getenv("CMP_TEST_DISPOSABLE_PROJECT_LOGS") != "1" {
		t.Skip("requires a disposable systemd host")
	}
	cfg, project, endpoint := makeProjectWebFixture(t)
	cfg.ProjectLogJournalctl = "/usr/bin/journalctl"
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	targets, paths, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	prepare := func(id, action string) Operation {
		t.Helper()
		key := (projectReleaseTarget{ProjectReleaseDescriptor: delivery.ProjectReleaseDescriptor{Name: project, Version: "v1"}, Action: action}).key()
		plan, err := prepareProjectReleasePreflight(ctx, paths[key], targets[key], delivery.ProjectResourceLimits{})
		if err != nil || !plan.valid() {
			t.Fatalf("preflight %s: %v", action, err)
		}
		return Operation{OperationInput: OperationInput{ID: id, Plan: *plan}}
	}
	observe := func(enable bool) ProjectLog {
		t.Helper()
		resources, err := collectNativeProjects(ctx, cfg.ProjectReleases, enable)
		if err != nil || len(resources) != 1 || !resources[0].valid() {
			t.Fatalf("project observation: %+v %v", resources, err)
		}
		observation := resources[0].Project
		return ProjectLog{Name: project, Version: observation.CurrentVersion, Revision: observation.LogRevision}
	}
	verify := func(job ProjectLog) {
		t.Helper()
		if err := exec.CommandContext(ctx, cfg.ProjectLogJournalctl, "--sync").Run(); err != nil {
			t.Fatal(err)
		}
		logs, err := readProjectJournal(ctx, cfg, job)
		if err != nil || len(logs) != 1 || logs[0].Code != "connection_refused" || logs[0].Level != "error" {
			t.Fatalf("project journal projection: %+v %v", logs, err)
		}
		raw, err := json.Marshal(logs)
		if err != nil || strings.Contains(string(raw), "native-project-fixture") {
			t.Fatalf("raw log text escaped the connector: %v", err)
		}
	}
	gate := func(context.Context) error { return nil }
	assertProjectWebOperation(t, ctx, cfg, prepare("log-deploy", "deploy"), true, gate, "running", false)
	assertProjectWebBody(t, endpoint, "v1")
	if hidden := observe(false); hidden.Revision != "" {
		t.Fatal("log projection was advertised without local opt-in")
	}
	before := observe(true)
	verify(before)
	assertProjectWebOperation(t, ctx, cfg, prepare("log-restart", "restart"), true, gate, "running", false)
	after := observe(true)
	if before.Revision == after.Revision {
		t.Fatal("restart did not change the journal revision")
	}
	if _, err := readProjectJournal(ctx, cfg, before); err == nil {
		t.Fatal("journal was read using a superseded invocation")
	}
	verify(after)
}
