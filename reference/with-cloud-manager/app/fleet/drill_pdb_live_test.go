package fleet

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFleetLivePDBDrill(t *testing.T) {
	dir := os.Getenv("CMP_FLEET_PDB_DRILL_DIR")
	if dir == "" {
		t.Skip("CMP_FLEET_PDB_DRILL_DIR must point to an isolated K3s PDB lab")
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(data))
	}
	container := read("fixture-name")
	label, err := exec.CommandContext(t.Context(), "docker", "--context", "colima", "inspect", "-f",
		`{{index .Config.Labels "dev.plumego.test-fixture"}}`, container).Output()
	if err != nil || !strings.HasPrefix(container, "plumego-pdb-drill-") || strings.TrimSpace(string(label)) != container {
		t.Fatal("isolated PDB test container required")
	}
	kubectl := func(ctx context.Context, args ...string) ([]byte, error) {
		command := append([]string{"--context", "colima", "exec", container, "kubectl", "--request-timeout=8s"}, args...)
		return exec.CommandContext(ctx, "docker", command...).CombinedOutput()
	}
	run := func(args ...string) string {
		t.Helper()
		output, err := kubectl(t.Context(), args...)
		if err != nil {
			t.Fatalf("lab kubectl: %v: %s", err, output)
		}
		return strings.TrimSpace(string(output))
	}
	target := PDBDrill{Namespace: "fleet-pdb-drill", Pod: "pdb-probe", Budget: "pdb-probe"}
	podNode := run("-n", target.Namespace, "get", "pod", target.Pod, "-o", "jsonpath={.spec.nodeName}")
	plan := Plan{ID: "lab", Site: "colima", Endpoint: "https://" + read("endpoint"), PDBDrill: &target,
		Nodes: []Node{{Name: podNode, Role: "server"}}}
	station := Station{Plan: plan}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
		defer cancel()
		if output, err := kubectl(ctx, "-n", target.Namespace, "patch", "pdb", target.Budget,
			"--type=merge", "-p", `{"spec":{"minAvailable":0}}`); err != nil {
			t.Errorf("restore fixture budget: %v: %s", err, output)
		}
	})
	clusterUID := read("cluster-uid")
	capture := func(allowed string, expectedCode int) DrillSample {
		t.Helper()
		run("-n", target.Namespace, "wait", "--timeout=8s", "--for=jsonpath={.status.disruptionsAllowed}="+allowed, "pdb/"+target.Budget)
		node := run("get", "node", podNode, "-o", `jsonpath={.metadata.uid} {.status.conditions[?(@.type=="Ready")].status}`)
		readyz := run("get", "--raw=/readyz?verbose")
		uid, ready, ok := strings.Cut(node, " ")
		etcd := strings.Contains(readyz, "[+]etcd ok") && strings.Contains(readyz, "[+]etcd-readiness ok")
		if !ok || ready != "True" || !etcd {
			t.Fatal("isolated PDB node is not Ready")
		}
		sample := DrillSample{PlanSHA: plan.digest(), ClusterUID: clusterUID, Observation: FleetObservation{
			Site: plan.Site, At: time.Now().UTC(), APIReady: true,
			Nodes: []NodeObservation{{Name: podNode, Role: "server", UID: uid, Condition: "ready", EtcdReady: &etcd}},
		}}
		probe, err := station.CapturePDBProbe(t.Context(), sample, filepath.Join(dir, "server-ca.crt"), filepath.Join(dir, "probe-token"))
		if err != nil || probe.HTTPStatus != expectedCode && (expectedCode != http.StatusCreated || probe.HTTPStatus != http.StatusOK) {
			t.Fatalf("PDB dry-run did not produce the expected result: %+v %v", probe, err)
		}
		sample.PDBProbe = &probe
		return sample
	}
	run("-n", target.Namespace, "patch", "pdb", target.Budget, "--type=merge", "-p", `{"spec":{"minAvailable":0}}`)
	before := capture("1", http.StatusCreated)
	run("-n", target.Namespace, "patch", "pdb", target.Budget, "--type=merge", "-p", `{"spec":{"minAvailable":1}}`)
	blocked := capture("0", http.StatusTooManyRequests)
	run("-n", target.Namespace, "patch", "pdb", target.Budget, "--type=merge", "-p", `{"spec":{"minAvailable":0}}`)
	after := capture("1", http.StatusCreated)
	result, err := CheckDrill(plan, "pdb-block", podNode, time.Minute, 3000, false, before, blocked, after)
	if err != nil || !result.Passed || result.PDB == nil {
		t.Fatalf("live PDB drill did not pass: %+v %v", result, err)
	}
	t.Logf("PDB generations %v returned HTTP %d → %d (%s) → %d for the same Ready Pod",
		result.PDB.Generations, before.PDBProbe.HTTPStatus, blocked.PDBProbe.HTTPStatus, blocked.PDBProbe.Cause, after.PDBProbe.HTTPStatus)
}
