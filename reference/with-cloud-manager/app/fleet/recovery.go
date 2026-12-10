package fleet

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/internal/provider/redfish"
)

//go:embed scripts/recovery-input.sh
var recoveryInputScript string

//go:embed scripts/recover.sh
var recoveryScript string

const recoveryRead = `set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
test "$(cat /var/lib/cloud-manager-k3s-recovery/owner)" = "$2"
exec /var/lib/cloud-manager-k3s-recovery/kubectl --kubeconfig /var/lib/cloud-manager-k3s-recovery/kubeconfig "--request-timeout=15s" get namespace kube-system -o jsonpath='{.metadata.uid}'
`

type Recovery struct {
	PlanSHA256     string  `json:"plan_sha256"`
	SnapshotSHA256 string  `json:"snapshot_sha256"`
	Address        string  `json:"address"`
	SystemID       string  `json:"system_id"`
	Binary         Release `json:"binary"`
}

type Restoration struct {
	Target              string     `json:"target"`
	SourceUID           string     `json:"source_uid"`
	SnapshotSHA256      string     `json:"snapshot_sha256"`
	CapturedAt          time.Time  `json:"captured_at"`
	RecoveredAt         *time.Time `json:"recovered_at,omitempty"`
	RestoreMilliseconds int64      `json:"restore_ms,omitempty"`
	State               string     `json:"state"`
}

func (r Recovery) Digest() string {
	data, _ := json.Marshal(r)
	return digest(data)
}

func (r Recovery) Validate(p Plan, b Backup) error {
	ip, err := netip.ParseAddr(r.Address)
	pods, _ := netip.ParsePrefix(p.PodCIDR)
	services, _ := netip.ParsePrefix(p.ServiceCIDR)
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || pods.Contains(ip) || services.Contains(ip) ||
		r.PlanSHA256 != p.digest() || r.SnapshotSHA256 != b.SHA256 ||
		r.Binary.Version != b.Version || !shaPattern.MatchString(r.Binary.SHA256) ||
		(r.Binary.Version == p.Version && r.Binary.SHA256 != p.BinarySHA256) ||
		!redfish.ValidUUID(r.SystemID) || r.SystemID != strings.ToLower(r.SystemID) {
		return errors.New("invalid recovery target or snapshot binding")
	}
	endpoint, _ := url.Parse(p.Endpoint)
	if endpoint.Hostname() == r.Address || slices.ContainsFunc(p.Nodes, func(n Node) bool {
		return n.Address == r.Address || n.SystemID == r.SystemID
	}) {
		return errors.New("restore target is part of the source fleet")
	}
	return nil
}

func (s Station) Recover(ctx context.Context, r Recovery, b Backup, snapshot io.Reader, binary, tokenPath string) (Restoration, error) {
	result := Restoration{Target: r.Address, SourceUID: b.ClusterUID, SnapshotSHA256: b.SHA256, CapturedAt: b.CapturedAt, State: "blocked"}
	if err := r.Validate(s.Plan, b); err != nil {
		return result, err
	}
	token, err := privateFile(tokenPath, 4096)
	if err != nil || len(bytes.TrimSpace(token)) < 16 {
		return result, errors.New("escrowed snapshot server token is required")
	}
	node := Node{Name: "recovery", Address: r.Address, SystemID: r.SystemID}
	if _, err := s.CheckHost(ctx, node); err != nil {
		return result, err
	}
	start := time.Now()
	if err := s.Stage(ctx, node, r.Binary, binary); err != nil {
		return result, err
	}
	endpoint, _ := url.Parse(s.Plan.Endpoint)
	production := []string{endpoint.Hostname()}
	for _, n := range s.Plan.Nodes[:3] {
		production = append(production, n.Address)
	}
	owner := r.Digest()
	for _, input := range []struct {
		name   string
		reader io.Reader
	}{{"token", bytes.NewReader(token)}, {"snapshot", snapshot}} {
		args := append([]string{r.SystemID, owner, input.name, b.SHA256}, production...)
		if _, err := s.Remote.Run(ctx, node, recoveryInputScript, args, input.reader); err != nil {
			return result, err
		}
	}
	result.State = "isolated_reset_requested"
	args := append([]string{r.SystemID, owner, r.Binary.SHA256}, production...)
	if _, err := s.Remote.Run(ctx, node, recoveryScript, args, nil); err != nil {
		return result, err
	}
	uid, err := s.Remote.Run(ctx, node, recoveryRead, []string{r.SystemID, owner}, nil)
	if err != nil || string(uid) != b.ClusterUID {
		return result, errors.New("restored cluster UID does not match snapshot")
	}
	now := time.Now().UTC()
	result.RecoveredAt, result.RestoreMilliseconds, result.State = &now, now.Sub(start).Milliseconds(), "isolated_restore_verified"
	return result, nil
}
