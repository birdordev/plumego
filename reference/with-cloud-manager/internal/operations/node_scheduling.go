package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const setNodeScheduling = "set-node-scheduling"
const nodeSchedulingTopic = "cmp.kubernetes.node-scheduling.v1"
const NodeSchedulingMigration = "0316_kubernetes_node_scheduling"
const NodeSchedulingAdmissionVersionMigration = "0322_node_scheduling_admission_version"
const NodeSchedulingObserved = "node_scheduling_observed"

type NodeSchedulingInput struct {
	Account       string `json:"account"`
	Region        string `json:"region"`
	AssetID       string `json:"asset_id"`
	Snapshot      string `json:"snapshot"`
	UID           string `json:"uid"`
	Name          string `json:"name"`
	Unschedulable *bool  `json:"unschedulable"`
}

type NodeSchedulingIntent struct {
	provider.NodeSchedulingChange
	Snapshot           string    `json:"snapshot"`
	OwnershipRevision  int64     `json:"ownership_revision,string"`
	CredentialRevision int64     `json:"credential_revision,string"`
	KubernetesVersion  string    `json:"kubernetes_version,omitempty"`
	VersionObservedAt  time.Time `json:"version_observed_at,omitzero"`
}

func (s Store) SubmitNodeScheduling(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input NodeSchedulingInput) (Operation, error) {
	if input.Unschedulable == nil || input.Snapshot == "" {
		return Operation{}, ErrInvalid
	}
	change := provider.NodeSchedulingChange{UID: input.UID, Name: input.Name, Unschedulable: *input.Unschedulable}
	if !change.Valid() {
		return Operation{}, ErrInvalid
	}
	body, err := json.Marshal(struct {
		NodeSchedulingInput
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, err
	}
	digest := sha256.Sum256(append([]byte(setNodeScheduling+"\x00"), body...))
	return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.KubernetesCluster, input.Account, input.Region,
		input.AssetID, setNodeScheduling, "", digest,
		func(ctx context.Context, tx *sql.Tx, actor identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
			if err := inventory.CheckKubernetesSiteOwner(ctx, tx, target, actor.Project); err != nil {
				return nil, err
			}
			if err := inventory.CheckNodeSchedulingTarget(ctx, tx, target, input.AssetID, input.Snapshot, change); err != nil {
				return nil, err
			}
			version, err := inventory.ReadWorkloadScaleClusterVersion(ctx, tx, target, input.AssetID)
			if err != nil {
				return nil, err
			}
			return func(id string) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_node_scheduling_intents
					(operation_id,uid,node_name,unschedulable,admission_snapshot_id,admission_cluster_version,admission_version_observed_at)
					VALUES ($1,$2,$3,$4,$5::uuid,NULLIF($6,''),CASE WHEN $6<>'' THEN $7::timestamptz END)`,
					id, change.UID, change.Name, change.Unschedulable, input.Snapshot, version.Version, version.ObservedAt)
				return err
			}, nil
		})
}

type nodeSchedulingRecord struct {
	NodeSchedulingIntent
	scopeID  int64
	observer creationObserver
}

func readNodeSchedulingIntent(ctx context.Context, tx *sql.Tx, id string) (nodeSchedulingRecord, error) {
	var row nodeSchedulingRecord
	var observed sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT i.uid,i.node_name,i.unschedulable,i.admission_snapshot_id::text,o.ownership_revision,
		o.credential_revision,COALESCE(i.admission_cluster_version,''),i.admission_version_observed_at,
		o.scope_id,i.observation_reviewer,i.observation_membership_revision,i.observation_credential_revision
		FROM cmp_node_scheduling_intents AS i JOIN cmp_instance_operations AS o USING(operation_id) WHERE i.operation_id=$1`, id).
		Scan(&row.UID, &row.Name, &row.Unschedulable, &row.Snapshot, &row.OwnershipRevision,
			&row.CredentialRevision, &row.KubernetesVersion, &observed,
			&row.scopeID, &row.observer.principal, &row.observer.membership, &row.observer.credential)
	if observed.Valid {
		row.VersionObservedAt = observed.Time.UTC()
	}
	return row, err
}

func checkNodeScheduling(ctx context.Context, tx *sql.Tx, w *work) error {
	row, err := readNodeSchedulingIntent(ctx, tx, w.ID)
	if err != nil {
		return err
	}
	w.NodeSchedulingIntent = &row.NodeSchedulingIntent
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, row.scopeID, row.observer, provider.KubernetesCluster)
	if err != nil {
		return err
	}
	if !row.Valid() {
		return identity.ErrAccountStale
	}
	if err := inventory.CheckKubernetesSiteOwner(ctx, tx, target, w.actor.Project); err != nil {
		return err
	}
	if beforeWrite {
		return inventory.CheckNodeSchedulingTarget(ctx, tx, target, w.AssetID, "", row.NodeSchedulingChange)
	}
	return nil
}

func readKubernetesOperationIntent(ctx context.Context, tx *sql.Tx, op *Operation) error {
	switch op.Action {
	case scaleWorkload:
		return readWorkloadScaleAdmission(ctx, tx, op)
	case restartWorkload:
		intent, err := readWorkloadRestartIntent(ctx, tx, op.ID)
		if err != nil {
			return err
		}
		op.WorkloadRestartIntent = &intent.WorkloadRestartIntent
	case drainNode:
		intent, err := readNodeDrainIntent(ctx, tx, op.ID, true)
		if err != nil {
			return err
		}
		op.NodeDrainIntent = &intent.NodeDrainIntent
	case setCronJobSuspension:
		intent, err := readCronJobSuspensionIntent(ctx, tx, op.ID)
		if err != nil {
			return err
		}
		op.CronJobSuspensionIntent = &intent.CronJobSuspensionIntent
	case setNodeScheduling:
		intent, err := readNodeSchedulingIntent(ctx, tx, op.ID)
		if err != nil {
			return err
		}
		op.NodeSchedulingIntent = &intent.NodeSchedulingIntent
	}
	return nil
}
