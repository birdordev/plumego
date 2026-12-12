package fleet

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/provider/redfish"
)

var (
	labelPattern     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	versionPattern   = regexp.MustCompile(`^v1\.[0-9]+\.[0-9]+\+k3s[0-9]+$`)
	shaPattern       = regexp.MustCompile(`^[a-f0-9]{64}$`)
	diskPattern      = regexp.MustCompile(`^/dev/disk/by-id/[a-zA-Z0-9_.:+-]{1,200}$`)
	partitionPattern = regexp.MustCompile(`-part[0-9]+$`)
	osVersionPattern = regexp.MustCompile(`^[a-zA-Z0-9.]{1,24}$`)
	sshUserPattern   = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
)

type Plan struct {
	Network      *NetworkPlan `json:"network,omitempty"`
	Acceptance   *Acceptance  `json:"acceptance,omitempty"`
	Enrollment   *Enrollment  `json:"enrollment,omitempty"`
	PDBDrill     *PDBDrill    `json:"pdb_drill,omitempty"`
	ID           string       `json:"id"`
	Tenant       string       `json:"tenant"`
	Project      string       `json:"project"`
	Site         string       `json:"site"`
	Endpoint     string       `json:"endpoint"`
	PodCIDR      string       `json:"pod_cidr"`
	ServiceCIDR  string       `json:"service_cidr"`
	Version      string       `json:"version"`
	BinarySHA256 string       `json:"binary_sha256"`
	OSID         string       `json:"os_id"`
	OSVersion    string       `json:"os_version"`
	SSHUser      string       `json:"ssh_user"`
	Nodes        []Node       `json:"nodes"`
}

type Node struct {
	Rack              string `json:"rack,omitempty"`
	Name              string `json:"name"`
	Role              string `json:"role"`
	Address           string `json:"address"`
	SystemID          string `json:"system_id"`
	Account           string `json:"account"`
	OwnershipRevision int64  `json:"ownership_revision"`
	PXE               *PXE   `json:"pxe,omitempty"`
}

type PXE struct {
	MAC         string `json:"mac"`
	Disk        string `json:"disk"`
	ImageSHA256 string `json:"image_sha256"`
	Installer   string `json:"installer"`
}

func ReadPlan(path string) (Plan, string, error) {
	var plan Plan
	file, err := os.Open(path)
	if err != nil {
		return plan, "", err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, 64<<10+1))
	if err != nil || len(data) > 64<<10 {
		return plan, "", errors.New("cannot read fleet plan")
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&plan) != nil || decoder.Decode(new(any)) != io.EOF {
		return plan, "", errors.New("invalid fleet plan JSON")
	}
	if err := plan.Validate(); err != nil {
		return plan, "", err
	}
	normalized, err := json.Marshal(plan)
	if err != nil {
		return plan, "", err
	}
	return plan, digest(normalized), nil
}

func (p Plan) Validate() error {
	if p.Network != nil {
		if err := p.Network.validate(p); err != nil {
			return err
		}
	}
	if p.Acceptance != nil && !p.Acceptance.valid() {
		return errors.New("invalid fleet acceptance settings")
	}
	if p.PDBDrill != nil && !p.PDBDrill.valid() {
		return errors.New("invalid fleet PDB drill settings")
	}
	if p.Enrollment != nil {
		if err := p.Enrollment.Validate(); err != nil {
			return err
		}
	}
	if !labelPattern.MatchString(p.ID) || !labelPattern.MatchString(p.Site) ||
		!models.ValidRequestSegment(p.Tenant) || !models.ValidRequestSegment(p.Project) ||
		!versionPattern.MatchString(p.Version) || !shaPattern.MatchString(p.BinarySHA256) ||
		!labelPattern.MatchString(p.OSID) || !osVersionPattern.MatchString(p.OSVersion) ||
		!sshUserPattern.MatchString(p.SSHUser) || len(p.Nodes) < 3 || len(p.Nodes) > 20 {
		return errors.New("invalid fleet configuration")
	}
	endpoint, err := url.Parse(p.Endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.Port() != "6443" ||
		endpoint.User != nil || endpoint.Path != "" || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" {
		return errors.New("endpoint must be a fixed HTTPS registration address on port 6443")
	}
	pods, podErr := netip.ParsePrefix(p.PodCIDR)
	services, serviceErr := netip.ParsePrefix(p.ServiceCIDR)
	if podErr != nil || serviceErr != nil || !pods.Addr().Is4() || !services.Addr().Is4() ||
		pods != pods.Masked() || services != services.Masked() || pods.Overlaps(services) ||
		pods.Bits() < 8 || pods.Bits() > 19 || services.Bits() < 12 || services.Bits() > 24 {
		return errors.New("invalid, overlapping or undersized cluster CIDRs")
	}
	if vip, err := netip.ParseAddr(endpoint.Hostname()); err == nil && (pods.Contains(vip) || services.Contains(vip)) {
		return errors.New("registration address overlaps a cluster CIDR")
	}
	names, addresses, uuids, macs := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, node := range p.Nodes {
		role := "agent"
		if i < 3 {
			role = "server"
		}
		address, err := netip.ParseAddr(node.Address)
		if !labelPattern.MatchString(node.Name) || (node.Rack != "" && !labelPattern.MatchString(node.Rack)) || node.Role != role || node.OwnershipRevision < 1 ||
			!models.ValidRequestSegment(node.Account) || !redfish.ValidUUID(node.SystemID) ||
			node.SystemID != strings.ToLower(node.SystemID) || err != nil || !address.Is4() ||
			!address.IsGlobalUnicast() || pods.Contains(address) || services.Contains(address) ||
			names[node.Name] || addresses[node.Address] || uuids[node.SystemID] {
			return fmt.Errorf("invalid or duplicate node at position %d", i+1)
		}
		names[node.Name], addresses[node.Address], uuids[node.SystemID] = true, true, true
		if node.PXE != nil {
			mac, err := net.ParseMAC(node.PXE.MAC)
			if err != nil || len(mac) != 6 || mac[0]&1 != 0 || allZero(mac) || mac.String() != node.PXE.MAC ||
				macs[node.PXE.MAC] || (!diskPattern.MatchString(node.PXE.Disk) || partitionPattern.MatchString(node.PXE.Disk)) ||
				!shaPattern.MatchString(node.PXE.ImageSHA256) || !models.ValidRequestSegment(node.PXE.Installer) {
				return fmt.Errorf("invalid PXE target for %s", node.Name)
			}
			macs[node.PXE.MAC] = true
		}
	}
	return nil
}

func allZero(b []byte) bool {
	return !slices.ContainsFunc(b, func(v byte) bool { return v != 0 })
}

func (p Plan) Select(names []string, max int) ([]Node, error) {
	if len(names) == 0 || len(names) > max {
		return nil, fmt.Errorf("select between 1 and %d nodes", max)
	}
	nodes := make([]Node, 0, len(names))
	for _, n := range p.Nodes {
		if slices.Contains(names, n.Name) {
			nodes = append(nodes, n)
		}
	}
	if len(nodes) != len(names) {
		return nil, errors.New("unknown or duplicate node selection")
	}
	return nodes, nil
}

func (p Plan) digest() string {
	data, _ := json.Marshal(p)
	return digest(data)
}

func (p Plan) nodeOwner(node Node) string {
	parts := []string{p.ID, p.Tenant, p.Project, p.Site, p.Endpoint, p.PodCIDR, p.ServiceCIDR,
		node.Name, node.Role, node.Address, node.SystemID}
	return digest([]byte(strings.Join(parts, "\x00")))
}

func (p Plan) operationKey(node Node, action string) string {
	return "fleet-" + digest([]byte(p.ID+"\x00"+p.Site+"\x00"+node.Account+"\x00"+
		node.SystemID+"\x00"+strconv.FormatInt(node.OwnershipRevision, 10)+"\x00"+action))
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func privateFile(path string, limit int64) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("private file path must be absolute")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("private file must be a regular file with owner-only permissions")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() > limit {
		return nil, errors.New("private file identity or size mismatch")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("cannot read private file")
	}
	return data, nil
}
