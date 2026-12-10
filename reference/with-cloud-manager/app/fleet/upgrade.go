package fleet

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

//go:embed scripts/upgrade.sh
var upgradeScript string

type Upgrade struct {
	PlanSHA256     string  `json:"plan_sha256"`
	SnapshotSHA256 string  `json:"snapshot_sha256"`
	Node           string  `json:"node"`
	Drain          string  `json:"drain_operation"`
	From           Release `json:"from"`
	Target         Release `json:"target"`
}

type UpgradeResult struct {
	Node    string `json:"node"`
	UID     string `json:"uid,omitempty"`
	Version string `json:"version,omitempty"`
	State   string `json:"state"`
}

func (u Upgrade) Digest() string {
	raw, _ := json.Marshal(u)
	return digest(raw)
}

func (u Upgrade) Validate(p Plan) error {
	if !shaPattern.MatchString(u.SnapshotSHA256) || !labelPattern.MatchString(u.Node) || !models.ValidRequestSegment(u.Drain) || u.PlanSHA256 != p.digest() ||
		u.From != (Release{p.Version, p.BinarySHA256}) || !shaPattern.MatchString(u.Target.SHA256) ||
		u.From.SHA256 == u.Target.SHA256 || !nextVersion(u.From.Version, u.Target.Version) {
		return errors.New("upgrade requires a pinned higher patch or adjacent minor release and drain receipt")
	}
	return nil
}

func nextVersion(from, to string) bool {
	if !versionPattern.MatchString(from) || !versionPattern.MatchString(to) {
		return false
	}
	fields := func(s string) [3]int {
		parts := strings.SplitN(s, "+k3s", 2)
		sem := strings.Split(parts[0], ".")
		minor, errMinor := strconv.Atoi(sem[1])
		patch, errPatch := strconv.Atoi(sem[2])
		build, errBuild := strconv.Atoi(parts[1])
		if errMinor != nil || errPatch != nil || errBuild != nil {
			return [3]int{-1}
		}
		return [3]int{minor, patch, build}
	}
	old, next := fields(from), fields(to)
	if old[0] < 0 || next[0] < 0 {
		return false
	}
	return next[0]-old[0] == 1 || next[0] == old[0] &&
		(next[1] > old[1] || next[1] == old[1] && next[2] > old[2])
}

func (c Cloud) verifiedDrain(ctx context.Context, p Plan, intent Upgrade, node ClusterNode, anchor string) error {
	var operation operations.Operation
	if err := c.request(ctx, projecthttp.Request{Target: c.project.JoinPath("operations", intent.Drain), Method: http.MethodGet,
		Status: http.StatusOK}, nil, &operation); err != nil {
		return err
	}
	drain := operation.NodeDrainIntent
	if operation.ID != intent.Drain || operation.AssetID != anchor || operation.Region != p.Site ||
		operation.Action != "drain-node" || operation.Status != "succeeded" || operation.OutcomeReason != operations.NodeDrainObserved ||
		drain == nil || drain.Name != node.Metadata.Name || drain.UID != node.Metadata.UID ||
		(drain.KubernetesVersion != intent.From.Version && drain.KubernetesVersion != intent.Target.Version) ||
		operation.UpdatedAt == nil || time.Since(*operation.UpdatedAt) > 24*time.Hour || time.Until(*operation.UpdatedAt) > time.Minute {
		return errors.New("approved current node drain completion required")
	}
	return nil
}

func (s Station) Upgrade(ctx context.Context, cloud Cloud, u Upgrade, b Backup, binary string) (UpgradeResult, error) {
	result := UpgradeResult{Node: u.Node, State: "blocked"}
	if err := u.Validate(s.Plan); err != nil {
		return result, err
	}
	if s.Plan.Enrollment == nil {
		return result, errors.New("fleet enrollment anchor is required for node approval verification")
	}
	if !b.validFor(s.Plan) || b.SHA256 != u.SnapshotSHA256 || time.Since(b.CapturedAt) > 24*time.Hour ||
		(b.Version != u.From.Version && b.Version != u.Target.Version) {
		return result, errors.New("fresh verified snapshot of this fleet is required")
	}
	selected, err := s.Plan.Select([]string{u.Node}, 1)
	if err != nil {
		return result, err
	}
	target := selected[0]
	server := s.observerFor(target)
	clusterUID, err := s.kubeUIDAt(ctx, server, "namespace", "", "kube-system")
	if err != nil || clusterUID != b.ClusterUID {
		return result, errors.New("snapshot cluster identity does not match live cluster")
	}
	anchor, err := s.kubeUIDAt(ctx, server, "namespace", "", s.Plan.Enrollment.Namespace)
	if err != nil {
		return result, err
	}
	before, err := s.upgradePreflight(ctx, server, target, u)
	if err != nil {
		return result, err
	}
	result.UID, result.Version = before.Metadata.UID, before.Status.NodeInfo.KubeletVersion
	if err := cloud.verifiedDrain(ctx, s.Plan, u, before, anchor); err != nil {
		return result, err
	}
	if err := s.maintenanceWorkloads(ctx, server, target.Name); err != nil {
		return result, err
	}
	if err := s.Stage(ctx, target, u.Target, binary); err != nil {
		return result, err
	}
	current, err := s.upgradePreflight(ctx, server, target, u)
	if err != nil || current.Metadata.UID != before.Metadata.UID {
		return result, errors.New("maintenance preconditions changed before restart")
	}
	if err := cloud.verifiedDrain(ctx, s.Plan, u, current, anchor); err != nil {
		return result, err
	}
	result.State = "restart_requested"
	if _, err := s.Remote.Run(ctx, target, upgradeScript, []string{
		target.SystemID, s.Plan.nodeOwner(target), u.From.SHA256, u.Target.SHA256,
	}, nil); err != nil {
		return result, err
	}

	wait, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.readyAPI(wait, server); err == nil {
			if nodes, err := s.clusterNodes(wait, server, true); err == nil {
				n := nodes[target.Name]
				if n.Metadata.UID != "" && (!n.matches(target) || n.Metadata.UID != before.Metadata.UID) {
					return result, errors.New("node identity changed during upgrade")
				}
				if n.Ready() && n.Spec.Unschedulable && n.Status.NodeInfo.KubeletVersion == u.Target.Version &&
					(target.Role != "server" || s.localEtcdReady(wait, target)) {
					if err := s.maintenanceWorkloads(wait, server, target.Name); err != nil {
						result.State = "business_probe_failed"
						return result, err
					}
					result.State, result.Version = "ready_for_scheduling_approval", u.Target.Version
					return result, nil
				}
			}
		}
		select {
		case <-wait.Done():
			return result, wait.Err()
		case <-ticker.C:
		}
	}
}

func (s Station) observerFor(exclude Node) Node {
	for _, candidate := range s.Plan.Nodes[:3] {
		if candidate.Name != exclude.Name {
			return candidate
		}
	}
	return s.Plan.Nodes[0]
}

func (s Station) upgradePreflight(ctx context.Context, server, target Node, u Upgrade) (ClusterNode, error) {
	if err := s.readyAPI(ctx, server); err != nil {
		return ClusterNode{}, err
	}
	cluster, err := s.clusterNodes(ctx, server, true)
	if err != nil || len(cluster) != len(s.Plan.Nodes) {
		return ClusterNode{}, errors.New("full cluster inventory required during maintenance")
	}
	for _, node := range s.Plan.Nodes {
		n := cluster[node.Name]
		if !n.matches(node) || !n.Ready() || n.Spec.Unschedulable != (node.Name == target.Name) {
			return ClusterNode{}, fmt.Errorf("node identity, readiness or scheduling check failed: %s", node.Name)
		}
		version := n.Status.NodeInfo.KubeletVersion
		if version != u.From.Version && version != u.Target.Version {
			return ClusterNode{}, fmt.Errorf("unexpected fleet node version: %s", node.Name)
		}
		if node.Role == "server" {
			if !s.localEtcdReady(ctx, node) {
				return ClusterNode{}, fmt.Errorf("etcd member not ready: %s", node.Name)
			}
			if target.Role == "agent" && version != u.Target.Version {
				return ClusterNode{}, errors.New("upgrade control plane before agents")
			}
		}
	}
	if err := s.drained(ctx, server, target.Name); err != nil {
		return ClusterNode{}, err
	}
	return cluster[target.Name], nil
}

func (s Station) localEtcdReady(ctx context.Context, server Node) bool {
	data, err := s.Kubernetes(ctx, server, nil, "get", "--raw=/readyz?verbose")
	return err == nil && strings.Contains(string(data), "[+]etcd ok") &&
		strings.Contains(string(data), "[+]etcd-readiness ok")
}

func (s Station) drained(ctx context.Context, server Node, target string) error {
	var list struct {
		Items []struct {
			Metadata struct {
				Annotations     map[string]string
				OwnerReferences []struct {
					APIVersion string
					Kind       string
					Controller *bool
				}
			}
		}
	}
	data, err := s.Kubernetes(ctx, server, nil, "get", "pods", "--all-namespaces", "--field-selector=spec.nodeName="+target, "-o", "json")
	if err != nil || json.Unmarshal(data, &list) != nil || list.Items == nil {
		return errors.New("unable to verify node has drained")
	}
	for _, pod := range list.Items {
		if pod.Metadata.Annotations["kubernetes.io/config.mirror"] != "" {
			continue
		}
		refs := pod.Metadata.OwnerReferences
		if len(refs) == 1 && refs[0].APIVersion == "apps/v1" && refs[0].Kind == "DaemonSet" &&
			refs[0].Controller != nil && *refs[0].Controller {
			continue
		}
		return errors.New("node still has a non-daemon, non-mirror pod")
	}
	return nil
}
