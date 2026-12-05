package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const drainNode = "drain-node"
const nodeDrainTopic = "cmp.kubernetes.node-drain.v1"
const NodeDrainMigration = "0317_kubernetes_node_drain"
const NodeDrainAdmissionVersionMigration = "0318_node_drain_admission_version"
const NodeDrainStorageMigration = "0341_kubernetes_node_drain_storage"
const NodeDrainObserved = "node_drain_observed"
const NodeDrainBodyLimit = 320 << 10
const maxNodeDrainSteps = 512
const maxNodeDrainSends = 8

var nodeDrainFingerprint = regexp.MustCompile(`^[0-9a-f]{64}$`)

type NodeDrainInput struct {
	Account     string `json:"account"`
	Region      string `json:"region"`
	AssetID     string `json:"asset_id"`
	Snapshot    string `json:"snapshot"`
	Fingerprint string `json:"fingerprint"`
	provider.NodeDrainTarget
	Pods []NodeDrainPodRef `json:"pods"`
}

type NodeDrainPodRef struct {
	Namespace          string `json:"namespace"`
	Name               string `json:"name"`
	UID                string `json:"uid"`
	StorageFingerprint string `json:"storage_fingerprint,omitempty"`
}

func (p NodeDrainPodRef) target(node provider.NodeDrainTarget) provider.PodEvictionTarget {
	return provider.PodEvictionTarget{Node: node, Namespace: p.Namespace, Name: p.Name, UID: p.UID, StorageFingerprint: p.StorageFingerprint}
}

func (input NodeDrainInput) normalize() ([]NodeDrainPodRef, error) {
	if input.Snapshot == "" || !input.Valid() || !nodeDrainFingerprint.MatchString(input.Fingerprint) ||
		len(input.Pods) == 0 || len(input.Pods) > maxNodeDrainSteps {
		return nil, ErrInvalid
	}
	pods := slices.Clone(input.Pods)
	byUID := make(map[string]struct{}, len(pods))
	byName := make(map[[2]string]struct{}, len(pods))
	for _, pod := range pods {
		key := [2]string{pod.Namespace, pod.Name}
		_, uidUsed := byUID[pod.UID]
		_, nameUsed := byName[key]
		if !pod.target(input.NodeDrainTarget).Valid() || uidUsed || nameUsed {
			return nil, ErrInvalid
		}
		byUID[pod.UID], byName[key] = struct{}{}, struct{}{}
	}
	slices.SortFunc(pods, func(a, b NodeDrainPodRef) int {
		if order := strings.Compare(a.Namespace, b.Namespace); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	return pods, nil
}

func (s Store) SubmitNodeDrain(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input NodeDrainInput) (Operation, error) {
	pods, err := input.normalize()
	if err != nil {
		return Operation{}, err
	}
	input.Pods = pods
	body, err := json.Marshal(struct {
		NodeDrainInput
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, err
	}
	rows, err := json.Marshal(pods)
	if err != nil {
		return Operation{}, err
	}
	digest := sha256.Sum256(append([]byte(drainNode+"\x00"), body...))
	return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.KubernetesCluster, input.Account, input.Region,
		input.AssetID, drainNode, "", digest,
		func(ctx context.Context, tx *sql.Tx, actor identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
			if err := inventory.CheckKubernetesSiteOwner(ctx, tx, target, actor.Project); err != nil {
				return nil, err
			}
			if err := inventory.CheckNodeDrainTarget(ctx, tx, target, input.AssetID, input.Snapshot, input.NodeDrainTarget); err != nil {
				return nil, err
			}
			version, err := inventory.ReadWorkloadScaleClusterVersion(ctx, tx, target, input.AssetID)
			if err != nil {
				return nil, err
			}
			if !provider.ValidKubernetesGitVersion(version.Version) || version.ObservedAt.IsZero() {
				return nil, identity.ErrAccountStale
			}
			return func(id string) error {
				if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_node_drain_intents
					(operation_id,node_uid,node_name,admission_snapshot_id,plan_fingerprint,admission_cluster_version,admission_version_observed_at)
					VALUES ($1,$2,$3,$4::uuid,$5,$6,$7)`,
					id, input.UID, input.Name, input.Snapshot, input.Fingerprint, version.Version, version.ObservedAt); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_node_drain_steps (operation_id,ordinal,namespace,pod_name,pod_uid,storage_fingerprint)
					SELECT $1,entry.ordinal,entry.pod->>'namespace',entry.pod->>'name',entry.pod->>'uid',COALESCE(entry.pod->>'storage_fingerprint','')
					FROM jsonb_array_elements($2::jsonb) WITH ORDINALITY AS entry(pod,ordinal)`, id, string(rows))
				return err
			}, nil
		})
}
