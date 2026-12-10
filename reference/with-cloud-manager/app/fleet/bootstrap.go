package fleet

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

const remoteKube = `set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
shift
exec /usr/local/lib/cloud-manager-k3s/kubectl --kubeconfig /etc/rancher/k3s/k3s.yaml "$@"`

//go:embed scripts/host-check.sh
var hostCheckScript string

//go:embed scripts/artifact.sh
var artifactScript string

//go:embed scripts/join.sh
var joinScript string

type Station struct {
	Plan   Plan
	Remote Remote
}

type HostCheck struct {
	Node         string `json:"node"`
	Architecture string `json:"architecture,omitempty"`
	Issue        string `json:"issue,omitempty"`
}

func (s Station) CheckHost(ctx context.Context, node Node) (string, error) {
	disk, mac := "", ""
	if node.PXE != nil {
		disk, mac = node.PXE.Disk, node.PXE.MAC
	}
	data, err := s.Remote.Run(ctx, node, hostCheckScript, []string{
		node.SystemID, s.Plan.OSID, s.Plan.OSVersion, node.Address, disk, mac,
	}, nil)
	if err != nil {
		return "", err
	}
	switch arch := strings.TrimSpace(string(data)); arch {
	case "aarch64", "x86_64":
		return arch, nil
	default:
		return "", errors.New("unsupported Linux architecture")
	}
}

func (s Station) Hosts(ctx context.Context, nodes []Node) ([]HostCheck, error) {
	var blocked error
	result := make([]HostCheck, 0, len(nodes))
	for _, node := range nodes {
		arch, err := s.CheckHost(ctx, node)
		item := HostCheck{Node: node.Name, Architecture: arch}
		if err != nil {
			item.Issue = "host_preflight_failed"
			blocked = errors.Join(blocked, fmt.Errorf("%s: %w", node.Name, err))
		}
		result = append(result, item)
	}
	return result, blocked
}

type Release struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

func (s Station) Stage(ctx context.Context, node Node, release Release, file string) error {
	if !versionPattern.MatchString(release.Version) || !shaPattern.MatchString(release.SHA256) {
		return errors.New("invalid k3s release")
	}
	binary, err := os.Open(file)
	if err != nil {
		return err
	}
	defer func() { _ = binary.Close() }()
	info, err := binary.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 250<<20 {
		return errors.New("invalid k3s binary size or type")
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, io.LimitReader(binary, 250<<20+1)); err != nil {
		return err
	}
	if hex.EncodeToString(sum.Sum(nil)) != release.SHA256 {
		return errors.New("k3s binary digest mismatch")
	}
	if _, err := binary.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err = s.Remote.Run(ctx, node, artifactScript, []string{node.SystemID, release.SHA256, release.Version}, io.LimitReader(binary, 250<<20+1))
	return err
}

type ClusterNode struct {
	Metadata struct {
		Name            string            `json:"name"`
		UID             string            `json:"uid"`
		ResourceVersion string            `json:"resourceVersion"`
		Labels          map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		Unschedulable bool `json:"unschedulable"`
	} `json:"spec"`
	Status struct {
		Capacity    map[string]string `json:"capacity"`
		Allocatable map[string]string `json:"allocatable"`
		NodeInfo    struct {
			SystemUUID     string `json:"systemUUID"`
			KubeletVersion string `json:"kubeletVersion"`
		} `json:"nodeInfo"`
		Addresses []struct {
			Type    string `json:"type"`
			Address string `json:"address"`
		} `json:"addresses"`
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
	} `json:"status"`
}

func (n ClusterNode) Ready() bool {
	for _, condition := range n.Status.Conditions {
		if condition.Type == "Ready" {
			return condition.Status == "True"
		}
	}
	return false
}

func (n ClusterNode) matches(node Node) bool {
	_, etcd := n.Metadata.Labels["node-role.kubernetes.io/etcd"]
	_, controlPlane := n.Metadata.Labels["node-role.kubernetes.io/control-plane"]
	if n.Metadata.Name != node.Name || n.Metadata.UID == "" || !strings.EqualFold(n.Status.NodeInfo.SystemUUID, node.SystemID) ||
		(node.Role == "server" && (!etcd || !controlPlane)) || (node.Role == "agent" && (etcd || controlPlane)) {
		return false
	}
	for _, address := range n.Status.Addresses {
		if address.Type == "InternalIP" && address.Address == node.Address {
			return true
		}
	}
	return false
}

func (s Station) Kubernetes(ctx context.Context, server Node, input io.Reader, args ...string) ([]byte, error) {
	return s.Remote.Run(ctx, server, remoteKube, append([]string{server.SystemID, "--request-timeout=30s"}, args...), input)
}

func (s Station) clusterNodes(ctx context.Context, server Node, fixedEndpoint bool) (map[string]ClusterNode, error) {
	args := []string{"get", "nodes", "-o", "json"}
	if fixedEndpoint {
		args = append(args, "--server="+s.Plan.Endpoint)
	}
	data, err := s.Kubernetes(ctx, server, nil, args...)
	var list struct{ Items []ClusterNode }
	if err != nil || json.Unmarshal(data, &list) != nil || len(list.Items) == 0 {
		return nil, errors.New("cannot read cluster nodes")
	}
	nodes := map[string]ClusterNode{}
	for _, n := range list.Items {
		if _, exists := nodes[n.Metadata.Name]; exists {
			return nil, errors.New("cluster returned duplicate nodes")
		}
		nodes[n.Metadata.Name] = n
	}
	return nodes, nil
}

func (s Station) Join(ctx context.Context, node Node, binary, tokenPath, agentTokenPath string) error {
	token, err := privateFile(tokenPath, 4096)
	if err != nil || len(bytes.TrimSpace(token)) < 16 {
		return errors.New("owner-only k3s join token required")
	}
	var agentToken []byte
	if node.Role == "server" {
		agentToken, err = privateFile(agentTokenPath, 4096)
		if err != nil || len(bytes.TrimSpace(agentToken)) < 16 || bytes.Equal(bytes.TrimSpace(token), bytes.TrimSpace(agentToken)) {
			return errors.New("distinct owner-only server and agent tokens required")
		}
	}
	if _, err := s.CheckHost(ctx, node); err != nil {
		return err
	}
	seed := s.Plan.Nodes[0]
	if node.Name != seed.Name {
		nodes, err := s.clusterNodes(ctx, seed, true)
		if err != nil || !nodes[seed.Name].matches(seed) || !nodes[seed.Name].Ready() {
			return errors.New("seed or fixed registration address unavailable")
		}
		if node.Role == "agent" {
			for _, server := range s.Plan.Nodes[:3] {
				if !nodes[server.Name].matches(server) || !nodes[server.Name].Ready() {
					return errors.New("all three server nodes must be ready before agents can join")
				}
			}
		}
		if node.Role == "server" {
			for _, earlier := range s.Plan.Nodes[:3] {
				if earlier.Name == node.Name {
					break
				}
				if !nodes[earlier.Name].matches(earlier) || !nodes[earlier.Name].Ready() {
					return errors.New("preceding server must be ready")
				}
			}
		}
		token, err = s.secureJoinToken(ctx, seed, node.Role, token)
		if err != nil {
			return err
		}
		if current, ok := nodes[node.Name]; ok && !current.matches(node) {
			return errors.New("node name is bound to a different identity")
		}
	}
	if err := s.Stage(ctx, node, Release{s.Plan.Version, s.Plan.BinarySHA256}, binary); err != nil {
		return err
	}
	if agentToken != nil {
		if _, err := s.Remote.Run(ctx, node, agentTokenScript, []string{node.SystemID}, bytes.NewReader(agentToken)); err != nil {
			return err
		}
	}
	_, err = s.Remote.Run(ctx, node, joinScript, []string{
		node.SystemID, s.Plan.BinarySHA256, s.Plan.nodeOwner(node), s.joinConfig(node), node.Role,
	}, bytes.NewReader(token))
	return err
}

const agentTokenScript = `set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
umask 077
store=/usr/local/lib/cloud-manager-k3s
exec 9>"$store/lock"
flock -w 20 9
tmp=$(mktemp "$store/agent-token.XXXXXXXX")
trap 'rm -f -- "$tmp"' EXIT
cat >"$tmp"
test -s "$tmp"
if [ -e "$store/agent-token" ]; then
    cmp -s "$tmp" "$store/agent-token"
else
    mv -fT -- "$tmp" "$store/agent-token"
fi
`

func (s Station) joinConfig(node Node) string {
	config := map[string]any{"node-name": node.Name, "node-ip": node.Address, "token-file": "/etc/cloud-manager/k3s/token"}
	if node.Role == "server" {
		endpoint, _ := url.Parse(s.Plan.Endpoint)
		config["tls-san"] = []string{endpoint.Hostname()}
		config["cluster-cidr"], config["service-cidr"] = s.Plan.PodCIDR, s.Plan.ServiceCIDR
		config["write-kubeconfig-mode"] = "0600"
		config["agent-token-file"] = "/usr/local/lib/cloud-manager-k3s/agent-token"
		config["secrets-encryption"] = true
		config["etcd-expose-metrics"] = false
	}
	if node.Name == s.Plan.Nodes[0].Name {
		config["cluster-init"] = true
	} else {
		config["server"] = s.Plan.Endpoint
	}
	data, _ := json.Marshal(config)
	return string(data)
}

type Delivery struct {
	Expected int            `json:"expected"`
	Ready    int            `json:"ready"`
	Servers  int            `json:"servers"`
	Agents   int            `json:"agents"`
	Nodes    []DeliveryNode `json:"nodes"`
}

type DeliveryNode struct {
	Name    string `json:"name"`
	UID     string `json:"uid,omitempty"`
	Role    string `json:"role"`
	Version string `json:"version,omitempty"`
	State   string `json:"state"`
}

func (s Station) CheckDelivery(ctx context.Context) (Delivery, error) {
	result := Delivery{Expected: len(s.Plan.Nodes)}
	seed := s.Plan.Nodes[0]
	if err := s.readyAPI(ctx, seed); err != nil {
		return result, err
	}
	cluster, err := s.clusterNodes(ctx, seed, true)
	if err != nil {
		return result, err
	}
	for _, expected := range s.Plan.Nodes {
		node, exists := cluster[expected.Name]
		item := DeliveryNode{Name: expected.Name, Role: expected.Role, UID: node.Metadata.UID, Version: node.Status.NodeInfo.KubeletVersion}
		switch {
		case !exists:
			item.State = "missing"
		case !node.matches(expected):
			item.State = "identity_mismatch"
		case !node.Ready():
			item.State = "not_ready"
		case node.Status.NodeInfo.KubeletVersion != s.Plan.Version:
			item.State = "version_mismatch"
		case node.Spec.Unschedulable:
			item.State = "cordoned"
		default:
			item.State = "ready"
			result.Ready++
			if expected.Role == "server" {
				result.Servers++
			} else {
				result.Agents++
			}
		}
		result.Nodes = append(result.Nodes, item)
	}
	if len(cluster) != result.Expected || result.Ready != result.Expected || result.Servers != 3 {
		return result, errors.New("fleet delivery gate failed")
	}
	return result, nil
}

func (s Station) readyAPI(ctx context.Context, server Node) error {
	data, err := s.Kubernetes(ctx, server, nil, "get", "--raw=/readyz?verbose", "--server="+s.Plan.Endpoint)
	if err != nil || !strings.Contains(string(data), "[+]etcd ok") ||
		!strings.Contains(string(data), "readyz check passed") {
		return errors.New("fixed API endpoint or etcd readiness failed")
	}
	return nil
}

const readSeedToken = `set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
exec cat "/var/lib/rancher/k3s/server/$2"
`

func (s Station) secureJoinToken(ctx context.Context, seed Node, role string, password []byte) ([]byte, error) {
	name := "token"
	if role == "agent" {
		name = "agent-token"
	}
	data, err := s.Remote.Run(ctx, seed, readSeedToken, []string{seed.SystemID, name}, nil)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(string(data))
	prefix, identity, ok := strings.Cut(token, "::")
	user, secret, found := strings.Cut(identity, ":")
	if !ok || !found || !strings.HasPrefix(prefix, "K10") || !shaPattern.MatchString(prefix[3:]) ||
		(user != "server" && user != "node") || !bytes.Equal([]byte(secret), bytes.TrimSpace(password)) {
		return nil, errors.New("seed did not return the approved CA-bound join token")
	}
	return []byte(token), nil
}
