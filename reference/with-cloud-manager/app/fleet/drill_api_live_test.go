package fleet

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFleetLiveAPIAuditProbe(t *testing.T) {
	dir := os.Getenv("CMP_FLEET_API_DRILL_DIR")
	if dir == "" {
		t.Skip("CMP_FLEET_API_DRILL_DIR must point to an isolated K3s audit lab")
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(data))
	}
	p := testPlan()
	p.Endpoint = "https://" + read("endpoint")
	p.Nodes[0].SystemID = strings.ToLower(read("dmi-id"))
	remote := liveAuditRemote{container: read("fixture-name"), backend: p.Nodes[0].Name}
	station := Station{Plan: p, Remote: remote}
	sample := DrillSample{PlanSHA: p.digest(), ClusterUID: read("cluster-uid"), Observation: healthyDrillObservation(p, time.Now().UTC())}
	probe, err := station.CaptureAPIProbe(t.Context(), sample, filepath.Join(dir, "server-ca.crt"), filepath.Join(dir, "probe-token"))
	if err != nil || probe.Backend != remote.backend || !probe.inWindow(probe.AuditedAt) {
		t.Fatalf("K3s did not supply matching audit evidence for the HTTPS probe: %+v %v", probe, err)
	}
	sample.ClusterUID = "other-cluster"
	if _, err := station.CaptureAPIProbe(t.Context(), sample, filepath.Join(dir, "server-ca.crt"), filepath.Join(dir, "probe-token")); err == nil {
		t.Fatal("K3s probe accepted a different cluster UID")
	}
}

type liveAuditRemote struct {
	container string
	backend   string
}

func (r liveAuditRemote) Run(ctx context.Context, n Node, script string, args []string, _ io.Reader) ([]byte, error) {
	if script != drillAPIAuditScript {
		return nil, errors.New("unexpected live audit command")
	}
	if n.Name != r.backend {
		return nil, nil
	}
	command := append([]string{"--context", "colima", "exec", r.container, "/bin/sh", "-c", script, "k3s-fleet"}, args...)
	return exec.CommandContext(ctx, "docker", command...).Output()
}
