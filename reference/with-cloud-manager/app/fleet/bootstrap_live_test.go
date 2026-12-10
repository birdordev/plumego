package fleet

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

type k3sLabRemote struct {
	container string
}

func (lab k3sLabRemote) Run(ctx context.Context, _ Node, script string, args []string, input io.Reader) ([]byte, error) {
	if script != remoteKube || len(args) < 2 {
		return nil, fmt.Errorf("unexpected script in k3s lab")
	}
	kubeArgs := []string{"exec", "-i", lab.container, "kubectl"}
	for _, arg := range args[1:] {
		// The test uses the local API on a disposable server without a site VIP.
		if !strings.HasPrefix(arg, "--server=") {
			kubeArgs = append(kubeArgs, arg)
		}
	}
	cmd := exec.CommandContext(ctx, "docker", kubeArgs...)
	cmd.Stdin = input
	return cmd.Output()
}

func TestFleetLiveK3sEnrollmentRBAC(t *testing.T) {
	lab := os.Getenv("CMP_FLEET_LAB")
	if lab == "" {
		t.Skip("CMP_FLEET_LAB must reference a disposable Docker k3s server")
	}
	const work = "fleet-acceptance-workload"
	const system = "fleet-acceptance-reader"
	station := Station{Plan: testPlan(), Remote: k3sLabRemote{lab}}
	seed := station.Plan.Nodes[0]
	if err := station.readyAPI(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	nodes, err := station.clusterNodes(t.Context(), seed, false)
	if err != nil {
		t.Fatal(err)
	}
	var servers int
	for _, n := range nodes {
		if _, etcd := n.Metadata.Labels["node-role.kubernetes.io/etcd"]; etcd && n.Ready() {
			servers++
		}
	}
	if servers != 3 {
		t.Fatalf("expected three live etcd nodes, got %d", servers)
	}
	if _, err := station.Kubernetes(t.Context(), seed, nil, "create", "namespace", work); err != nil {
		t.Fatal(err)
	}
	enrollment := Enrollment{Namespace: system, Connector: "fleet-lab", Principal: "agent", Namespaces: []string{work}}
	t.Cleanup(func() {
		ctx := context.WithoutCancel(t.Context())
		digest := digest([]byte(system))[:20]
		if _, err := station.Kubernetes(ctx, seed, nil, "delete", "clusterrole,clusterrolebinding", "k3s-fleet-"+digest, "--ignore-not-found"); err != nil {
			t.Error(err)
		}
		if _, err := station.Kubernetes(ctx, seed, nil, "delete", "namespace", work, system, "--ignore-not-found", "--wait=false"); err != nil {
			t.Error(err)
		}
	})
	for i := 0; i < 2; i++ {
		if err := station.applyObjects(t.Context(), enrollment.identityObjects()); err != nil {
			t.Fatal(err)
		}
	}
	if uid, err := station.kubeUID(t.Context(), "serviceaccount", system, "reader"); err != nil || uid == "" {
		t.Fatalf("connector service account identity unavailable: %v", err)
	}
	for _, check := range []struct {
		verb, resource, ns string
		allowed            bool
	}{
		{"list", "nodes", "", true}, {"list", "pods", work, true},
		{"list", "pods", "default", false}, {"patch", "deployments.apps", work, false},
		{"get", "pods", work, true}, {"get", "secrets", work, false},
	} {
		got, err := station.Kubernetes(t.Context(), seed, nil, "auth", "can-i", check.verb, check.resource,
			"--as=system:serviceaccount:"+system+":reader", "-n", check.ns)
		if check.allowed != (strings.TrimSpace(string(got)) == "yes") || check.allowed && err != nil {
			t.Errorf("authorization check %s %s in %s: %q, %v", check.verb, check.resource, check.ns, got, err)
		}
	}
}
