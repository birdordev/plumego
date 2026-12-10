package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type Retirement struct {
	PlanSHA     string `json:"plan_sha256"`
	Node        string `json:"node"`
	NodeUID     string `json:"node_uid"`
	Drain       string `json:"drain_operation"`
	Shutdown    string `json:"shutdown_operation"`
	SnapshotSHA string `json:"snapshot_sha256"`
}

type RetirementReport struct {
	Retirement
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

func (r Retirement) Digest() string {
	raw, _ := json.Marshal(r)
	return digest(raw)
}

func (r Retirement) Validate(p Plan, b Backup) error {
	if r.PlanSHA != p.digest() || !labelPattern.MatchString(r.Node) || !labelPattern.MatchString(r.NodeUID) ||
		!models.ValidRequestSegment(r.Drain) || !models.ValidRequestSegment(r.Shutdown) ||
		!shaPattern.MatchString(r.SnapshotSHA) || r.SnapshotSHA != b.SHA256 || r.Drain == r.Shutdown {
		return errors.New("retirement requires an approved fleet, old node UID, drain, shutdown and backup")
	}
	return nil
}

func (s Station) Retire(ctx context.Context, c Cloud, r Retirement, backup Backup) (RetirementReport, error) {
	out := RetirementReport{Retirement: r, State: "blocked"}
	if err := r.Validate(s.Plan, backup); err != nil {
		return out, err
	}
	if s.Plan.Enrollment == nil || !backup.validFor(s.Plan) || time.Since(backup.CapturedAt) > 24*time.Hour ||
		backup.Version != s.Plan.Version {
		return out, errors.New("retirement requires the enrolled cluster and its fresh current-version backup")
	}
	selected, err := s.Plan.Select([]string{r.Node}, 1)
	if err != nil {
		return out, err
	}
	target := selected[0]
	server := s.observerFor(target)
	if err := s.readyAPI(ctx, server); err != nil {
		return out, err
	}
	cluster, err := s.clusterNodes(ctx, server, true)
	if err != nil {
		return out, err
	}
	for _, planned := range s.Plan.Nodes {
		if planned.Name == target.Name {
			continue
		}
		n, ok := cluster[planned.Name]
		if !ok || !n.matches(planned) || !n.Ready() || n.Spec.Unschedulable ||
			(planned.Role == "server" && !s.localEtcdReady(ctx, planned)) {
			return out, fmt.Errorf("remaining member is not ready: %s", planned.Name)
		}
	}
	clusterUID, err := s.kubeUIDAt(ctx, server, "namespace", "", "kube-system")
	if err != nil || clusterUID != backup.ClusterUID {
		return out, errors.New("backup belongs to a different cluster")
	}
	anchor, err := s.kubeUIDAt(ctx, server, "namespace", "", s.Plan.Enrollment.Namespace)
	if err != nil {
		return out, err
	}
	if err := c.retirementEvidence(ctx, s.Plan, target, r, anchor); err != nil {
		return out, err
	}
	if current, exists := cluster[target.Name]; exists {
		if !current.matches(target) || current.Metadata.UID != r.NodeUID || !current.Spec.Unschedulable ||
			current.Metadata.ResourceVersion == "" {
			return out, errors.New("old node identity or scheduling state changed")
		}
		if err := s.drained(ctx, server, target.Name); err != nil {
			return out, err
		}
		if err := s.deleteNode(ctx, server, target.Name, r.NodeUID, current.Metadata.ResourceVersion); err != nil {
			out.State = "reconcile_required"
			out.Reason = "node_delete_unconfirmed"
			return out, err
		}
	}
	cluster, err = s.clusterNodes(ctx, server, true)
	if err != nil {
		return out, err
	}
	if _, exists := cluster[target.Name]; exists {
		out.State = "reconcile_required"
		out.Reason = "old_node_still_present"
		return out, errors.New("cannot confirm old node absence")
	}
	if target.Role == "server" {
		if err := s.confirmRetiredMember(ctx, server, target); err != nil {
			out.State = "reconcile_required"
			out.Reason = "etcd_membership_unconfirmed"
			return out, err
		}
	}
	out.State = "retired"
	return out, nil
}

func (c Cloud) retirementEvidence(ctx context.Context, p Plan, node Node, r Retirement, anchor string) error {
	var drain operations.Operation
	var stop operations.Operation
	for _, request := range []struct {
		id     string
		result *operations.Operation
	}{{r.Drain, &drain}, {r.Shutdown, &stop}} {
		if err := c.request(ctx, projecthttp.Request{Target: c.project.JoinPath("operations", request.id), Method: http.MethodGet, Status: http.StatusOK}, nil, request.result); err != nil {
			return err
		}
	}
	intent := drain.NodeDrainIntent
	if drain.ID != r.Drain || drain.AssetID != anchor || drain.Region != p.Site || drain.Action != "drain-node" ||
		drain.Status != "succeeded" || drain.OutcomeReason != operations.NodeDrainObserved || intent == nil ||
		intent.UID != r.NodeUID || intent.Name != node.Name || intent.KubernetesVersion != p.Version ||
		drain.UpdatedAt == nil || time.Since(*drain.UpdatedAt) > 24*time.Hour || time.Until(*drain.UpdatedAt) > time.Minute {
		return errors.New("current approved drain receipt for the old node is required")
	}
	if stop.ID != r.Shutdown || !validOperation(stop, p, node, "shutdown-bare-metal") ||
		stop.Status != "succeeded" || stop.UpdatedAt == nil || stop.UpdatedAt.Before(*drain.UpdatedAt) || time.Until(*stop.UpdatedAt) > time.Minute {
		return errors.New("approved post-drain shutdown receipt for the old hardware is required")
	}
	assets, err := c.bareMetal(ctx, node.Account, p.Site)
	if err != nil {
		return err
	}
	asset, ok := assets[node.SystemID]
	if !ok || asset.Status != "off" || asset.State != "observed" || asset.OwnershipRevision != node.OwnershipRevision ||
		asset.Project != p.Project || time.Since(asset.ObservedAt) > 15*time.Minute ||
		time.Until(asset.ObservedAt) > time.Minute || asset.ObservedAt.Before(*stop.UpdatedAt) {
		return errors.New("fresh independent powered-off snapshot of the old hardware is required")
	}
	return nil
}

func (s Station) deleteNode(ctx context.Context, server Node, name, uid, revision string) error {
	body, err := json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "DeleteOptions",
		"preconditions": map[string]string{"uid": uid, "resourceVersion": revision},
	})
	if err != nil {
		return err
	}
	_, err = s.Kubernetes(ctx, server, bytes.NewReader(body), "delete", "--raw=/api/v1/nodes/"+url.PathEscape(name), "-f", "-", "--server="+s.Plan.Endpoint)
	return err
}

const etcdMembersScript = `set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
tls=/var/lib/rancher/k3s/server/tls/etcd
exec /usr/local/bin/etcdctl --dial-timeout=5s --command-timeout=8s --endpoints=https://127.0.0.1:2379 --cacert="$tls/server-ca.crt" --cert="$tls/client.crt" --key="$tls/client.key" member list -w json
`

func (s Station) confirmRetiredMember(ctx context.Context, server, target Node) error {
	var view struct {
		Members []struct {
			PeerURLs  []string
			IsLearner bool
		}
	}
	data, err := s.Remote.Run(ctx, server, etcdMembersScript, []string{server.SystemID}, nil)
	if err != nil || json.Unmarshal(data, &view) != nil || len(view.Members) != 2 {
		return errors.New("expected two surviving etcd voting members")
	}
	seen := map[string]bool{}
	for _, member := range view.Members {
		if member.IsLearner || len(member.PeerURLs) != 1 || seen[member.PeerURLs[0]] {
			return errors.New("unexpected etcd voting membership")
		}
		seen[member.PeerURLs[0]] = true
	}
	for _, peer := range s.Plan.Nodes[:3] {
		if peer.Name != target.Name && !seen["https://"+peer.Address+":2380"] {
			return errors.New("expected surviving etcd peer addresses not confirmed")
		}
	}
	return nil
}
