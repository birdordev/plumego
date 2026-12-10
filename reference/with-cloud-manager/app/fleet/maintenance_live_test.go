package fleet

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (lab k3sLabRemote) Stream(ctx context.Context, _ Node, script string, args []string, input io.Reader, output io.Writer) error {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"exec", "-i", lab.container, "sh", "-c", script, "fleet-test"}, args...)...)
	cmd.Stdin, cmd.Stdout = input, output
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func TestFleetLiveBackupAndIsolatedReadback(t *testing.T) {
	source, isolated := os.Getenv("CMP_FLEET_LAB"), os.Getenv("CMP_FLEET_RECOVERY_LAB")
	if source == "" || isolated == "" || source == isolated {
		t.Skip("separate disposable source and recovery containers are required")
	}
	run := func(container string, input io.Reader, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "docker", append([]string{"exec", "-i", container}, args...)...)
		cmd.Stdin = input
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s command failed: %v", container, err)
		}
		return strings.TrimSpace(string(out))
	}
	if net := strings.TrimSpace(dockerField(t, isolated, "{{.HostConfig.NetworkMode}}")); net != "none" {
		t.Fatal("recovery lab container must have no external network")
	}
	p := testPlan()
	seed := &p.Nodes[0]
	seed.Name = run(source, nil, "hostname")
	seed.Address = run(source, nil, "kubectl", "get", "node", seed.Name, "-o", "jsonpath={.status.addresses[?(@.type=='InternalIP')].address}")
	seed.SystemID = strings.ToLower(run(source, nil, "cat", "/sys/class/dmi/id/product_uuid"))
	s := Station{Plan: p, Remote: k3sLabRemote{source}}
	const marker = "fleet-backup-proof"
	run(source, nil, "kubectl", "-n", "default", "create", "configmap", marker, "--from-literal=proof=fleet-recovery-pass")
	t.Cleanup(func() {
		cmd := exec.Command("docker", "exec", source, "kubectl", "-n", "default", "delete", "configmap", marker, "--ignore-not-found")
		if err := cmd.Run(); err != nil {
			t.Error(err)
		}
	})
	run(source, nil, "sh", "-c", "mkdir -p /usr/local/lib/cloud-manager-k3s; ln -sf /bin/k3s /usr/local/lib/cloud-manager-k3s/active; touch /etc/rancher/k3s/config.yaml")
	parent := t.TempDir()
	if err := os.Chmod(parent, 0700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "backup")
	b, err := s.Backup(t.Context(), *seed, dir)
	if err != nil {
		t.Fatal(err)
	}
	_, snapshot, err := ReadBackup(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	run(isolated, snapshot, "sh", "-c", "umask 077; cat > /tmp/fleet-test.snapshot")
	// 在没有外部网卡的网络命名空间中，为 k3s 配置本地默认路由。
	run(isolated, nil, "sh", "-c",
		"ip link add fleetrestore0 type veth peer name fleetpeer0 && ip addr add 192.0.2.10/24 dev fleetrestore0 && ip link set fleetrestore0 up && ip link set fleetpeer0 up && ip route add default via 192.0.2.254 dev fleetrestore0")
	const recoveryConfig = `data-dir: /tmp/fleet-recovery-data
token-file: /tmp/fleet-test.token
https-listen-port: 16443
bind-address: 127.0.0.1
write-kubeconfig: /tmp/fleet-test.kubeconfig
disable-agent: true
disable-scheduler: true
disable-cloud-controller: true
disable-helm-controller: true
etcd-s3: false
`
	run(isolated, strings.NewReader(recoveryConfig), "sh", "-c", "umask 077; cat > /tmp/fleet-test.config")
	token := run(source, nil, "cat", "/var/lib/rancher/k3s/server/token")
	run(isolated, strings.NewReader(token), "sh", "-c",
		"umask 077; mkdir -p /tmp/fleet-recovery-data/server; cat > /tmp/fleet-test.token; cp /tmp/fleet-test.token /tmp/fleet-recovery-data/server/token")
	run(isolated, nil, "k3s", "server", "--config", "/tmp/fleet-test.config", "--cluster-reset",
		"--cluster-reset-restore-path", "/tmp/fleet-test.snapshot")
	cmd := exec.CommandContext(t.Context(), "docker", "exec", "-d", isolated, "k3s", "server", "--config", "/tmp/fleet-test.config")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(t.Context(), 85*time.Second)
	defer cancel()
	for {
		out, err := exec.CommandContext(wait, "docker", "exec", isolated, "kubectl", "--kubeconfig", "/tmp/fleet-test.kubeconfig",
			"--request-timeout=4s", "get", "configmap", marker, "-o", "jsonpath={.data.proof}").Output()
		if err == nil && string(out) == "fleet-recovery-pass" {
			break
		}
		select {
		case <-wait.Done():
			t.Fatal("restored API did not return the known snapshot payload")
		case <-time.After(time.Second):
		}
	}
	uid := run(isolated, nil, "kubectl", "--kubeconfig", "/tmp/fleet-test.kubeconfig", "get", "ns", "kube-system", "-o", "jsonpath={.metadata.uid}")
	if uid != b.ClusterUID {
		t.Fatal("restored namespace UID differs from backup")
	}
	recovered := Station{Remote: recoveryLab{isolated}}
	probe := RecoveryProbe{Namespace: "default", Name: marker, Key: "proof", SHA256: digest([]byte("fleet-recovery-pass"))}
	if err := recovered.checkRestoredMarker(t.Context(), Node{}, "fixture", probe); err != nil {
		t.Fatal(err)
	}
	probe.SHA256 = digest([]byte("other"))
	if err := recovered.checkRestoredMarker(t.Context(), Node{}, "fixture", probe); err == nil {
		t.Fatal("recovery probe accepted an incorrect approved checksum")
	}

}

func dockerField(t *testing.T, container, field string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "docker", "inspect", "--format", field, container).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestFleetLivePendingPodBlocksMaintenance(t *testing.T) {
	if os.Getenv("CMP_FLEET_LAB") == "" {
		t.Skip("CMP_FLEET_LAB must reference a disposable Docker k3s server")
	}
	s := Station{Plan: testPlan(), Remote: k3sLabRemote{os.Getenv("CMP_FLEET_LAB")}}
	seed := s.Plan.Nodes[0]
	nodes, err := s.clusterNodes(t.Context(), seed, false)
	if err != nil {
		t.Fatal(err)
	}
	target := "fleet-server-3"
	if !nodes[target].Ready() || !s.localEtcdReady(t.Context(), seed) {
		t.Fatal("live test requires a healthy 3-server k3s fleet")
	}
	const pod = "fleet-maintenance-blocker"
	manifest := `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"` + pod + `","namespace":"default"},
"spec":{"nodeName":"` + target + `","containers":[{"name":"test","image":"alpine:3.20","command":["sleep","120"]}]}}`
	if _, err := s.Kubernetes(t.Context(), seed, strings.NewReader(manifest), "create", "-f", "-"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, err := s.Kubernetes(context.WithoutCancel(t.Context()), seed, nil, "delete", "pod", pod,
			"--grace-period=0", "--force", "--ignore-not-found", "--wait=false")
		if err != nil {
			t.Error(err)
		}
	})
	if err := s.drained(t.Context(), seed, target); err == nil || !strings.Contains(err.Error(), "still has") {
		t.Fatalf("running or pending real Pod failed to block node maintenance: %v", err)
	}
}

type recoveryLab struct{ container string }

func (lab recoveryLab) Run(ctx context.Context, _ Node, script string, args []string, _ io.Reader) ([]byte, error) {
	if script != recoveryConfigMap || len(args) != 4 {
		return nil, os.ErrInvalid
	}
	return exec.CommandContext(ctx, "docker", "exec", lab.container, "kubectl", "--kubeconfig",
		"/tmp/fleet-test.kubeconfig", "get", "-n", args[2], "configmap", args[3], "-o", "json").Output()
}
