package fleet

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/provider/redfish"
)

//go:embed scripts/reboot.sh
var rebootScript string

const bootIDScript = `set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
test "$(cat /usr/local/lib/cloud-manager-k3s/owner)" = "$2"
exec cat /proc/sys/kernel/random/boot_id
`

type Reboot struct {
	PlanSHA     string `json:"plan_sha256"`
	SnapshotSHA string `json:"snapshot_sha256"`
	Node        string `json:"node"`
	NodeUID     string `json:"node_uid"`
	Drain       string `json:"drain_operation"`
	BootID      string `json:"boot_id"`
}

type RebootResult struct {
	Node    string `json:"node"`
	NodeUID string `json:"node_uid"`
	BootID  string `json:"boot_id,omitempty"`
	State   string `json:"state"`
}

func (r Reboot) Digest() string {
	raw, _ := json.Marshal(r)
	return digest(raw)
}

func (r Reboot) Validate(p Plan, b Backup) error {
	if r.PlanSHA != p.digest() || !shaPattern.MatchString(r.SnapshotSHA) || r.SnapshotSHA != b.SHA256 ||
		!labelPattern.MatchString(r.Node) || !labelPattern.MatchString(r.NodeUID) ||
		!models.ValidRequestSegment(r.Drain) || !redfish.ValidUUID(r.BootID) ||
		r.BootID != strings.ToLower(r.BootID) {
		return errors.New("reboot requires the current fleet, node and boot identities, approved drain and backup")
	}
	return nil
}

func (s Station) BootID(ctx context.Context, n Node) (string, error) {
	raw, err := s.Remote.Run(ctx, n, bootIDScript, []string{n.SystemID, s.Plan.nodeOwner(n)}, nil)
	id := strings.TrimSpace(string(raw))
	if err != nil || !redfish.ValidUUID(id) || id != strings.ToLower(id) {
		return "", errors.New("cannot read boot identity from managed host")
	}
	return id, nil
}

func (s Station) Reboot(ctx context.Context, c Cloud, r Reboot, b Backup) (RebootResult, error) {
	result := RebootResult{Node: r.Node, NodeUID: r.NodeUID, State: "blocked"}
	if err := r.Validate(s.Plan, b); err != nil {
		return result, err
	}
	if s.Plan.Enrollment == nil || !b.validFor(s.Plan) || b.Version != s.Plan.Version || time.Since(b.CapturedAt) > 24*time.Hour {
		return result, errors.New("reboot requires a fresh current-version backup from the enrolled fleet")
	}
	nodes, err := s.Plan.Select([]string{r.Node}, 1)
	if err != nil {
		return result, err
	}
	target := nodes[0]
	server := s.observerFor(target)
	anchor, err := s.kubeUIDAt(ctx, server, "namespace", "", s.Plan.Enrollment.Namespace)
	if err != nil {
		return result, err
	}
	uid, err := s.kubeUIDAt(ctx, server, "namespace", "", "kube-system")
	if err != nil || uid != b.ClusterUID {
		return result, errors.New("backup cluster identity mismatch")
	}
	release := Release{s.Plan.Version, s.Plan.BinarySHA256}
	change := Upgrade{From: release, Target: release, Drain: r.Drain, Node: r.Node}
	before, err := s.upgradePreflight(ctx, server, target, change)
	if err != nil {
		return result, err
	}
	if before.Metadata.UID != r.NodeUID {
		return result, errors.New("node changed since approval")
	}
	if err := c.verifiedDrain(ctx, s.Plan, change, before, anchor); err != nil {
		return result, err
	}
	if err := s.maintenanceWorkloads(ctx, server, target.Name); err != nil {
		return result, err
	}
	boot, err := s.BootID(ctx, target)
	if err != nil {
		return result, err
	}
	if boot == r.BootID {
		result.State = "reboot_requested"
		args := []string{target.SystemID, s.Plan.nodeOwner(target), r.BootID, r.Digest()}
		// SSH 可能因重启断开，之后只用新的启动 ID 确认结果。
		_, sendErr := s.Remote.Run(ctx, target, rebootScript, args, nil)
		finished, err := s.waitForReboot(ctx, server, target, r, change)
		if err != nil {
			return result, errors.Join(sendErr, err)
		}
		boot = finished
	}
	result.BootID = boot
	if err := s.maintenanceWorkloads(ctx, server, target.Name); err != nil {
		result.State = "business_probe_failed"
		return result, err
	}
	result.State = "ready_for_scheduling_approval"
	return result, nil
}

func (s Station) waitForReboot(ctx context.Context, server, target Node, r Reboot, change Upgrade) (string, error) {
	wait, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		if boot, err := s.BootID(wait, target); err == nil && boot != r.BootID {
			node, err := s.upgradePreflight(wait, server, target, change)
			if err == nil {
				if node.Metadata.UID != r.NodeUID {
					return "", errors.New("node UID changed after reboot")
				}
				return boot, nil
			}
		}
		select {
		case <-wait.Done():
			return "", wait.Err()
		case <-tick.C:
		}
	}
}
