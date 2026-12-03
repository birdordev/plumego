package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const restartWorkload = "restart-workload"
const workloadRestartTopic = "cmp.kubernetes.workload-restart.v1"
const WorkloadRestartMigration = "0300_workload_restart"
const WorkloadRestartAdmissionMigration = "0301_workload_restart_admission"
const KubernetesSiteRolloutMigration = "0314_kubernetes_site_rollout"
const WorkloadRestartConverged = "workload_restart_converged"

func MigrateWorkloadOperations(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, WorkloadRestartMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkloadRestartAdmissionMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkloadOperationCooldownMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, KubernetesSiteRolloutMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, NodeSchedulingMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, NodeDrainMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, NodeDrainAdmissionVersionMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, NodeSchedulingAdmissionVersionMigration)
}

type WorkloadRestartInput struct {
	Account  string `json:"account"`
	Region   string `json:"region"`
	AssetID  string `json:"asset_id"`
	Snapshot string `json:"snapshot"`
	provider.WorkloadScaleTarget
}

type WorkloadRestartIntent struct {
	provider.WorkloadRestartChange
	Snapshot           string    `json:"snapshot"`
	KubernetesVersion  string    `json:"kubernetes_version,omitempty"`
	VersionObservedAt  time.Time `json:"version_observed_at,omitzero"`
	CredentialRevision int64     `json:"credential_revision,string"`
	OwnershipRevision  int64     `json:"ownership_revision,string"`
}

func (s Store) SubmitWorkloadRestart(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input WorkloadRestartInput) (Operation, error) {
	if !input.Valid() || input.Snapshot == "" {
		return Operation{}, ErrInvalid
	}
	body, err := json.Marshal(struct {
		WorkloadRestartInput
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, err
	}
	digest := sha256.Sum256(append([]byte(restartWorkload+"\x00"), body...))
	return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.KubernetesCluster, input.Account, input.Region,
		input.AssetID, restartWorkload, "", digest,
		func(ctx context.Context, tx *sql.Tx, _ identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
			if !provider.SupportsWorkloadOperations(target.Provider) {
				return nil, ErrInvalid
			}
			workload, err := inventory.WorkloadScaleTarget(ctx, tx, target, input.AssetID, input.Snapshot, input.WorkloadScaleTarget)
			if err != nil {
				return nil, err
			}
			change := provider.WorkloadRestartChange{WorkloadScaleTarget: input.WorkloadScaleTarget, Generation: workload.Generation}
			if workload.Desired != nil {
				change.Replicas = *workload.Desired
			}
			if !change.Valid() {
				return nil, identity.ErrAccountStale
			}
			version, err := inventory.ReadWorkloadScaleClusterVersion(ctx, tx, target, input.AssetID)
			if err != nil {
				return nil, err
			}
			return func(id string) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_workload_restart_intents
					(operation_id,uid,namespace,kind,name,generation,replicas,admission_snapshot_id,admission_cluster_version,admission_version_observed_at)
					VALUES ($1,$2,$3,$4,$5,$6,$7,$8::uuid,NULLIF($9,''),CASE WHEN $9<>'' THEN $10::timestamptz END)`,
					id, change.UID, change.Namespace, change.Kind, change.Name, change.Generation, change.Replicas,
					input.Snapshot, version.Version, version.ObservedAt)
				return err
			}, nil
		})
}

type workloadRestartRecord struct {
	WorkloadRestartIntent
	scopeID  int64
	observer creationObserver
}

func readWorkloadRestartIntent(ctx context.Context, tx *sql.Tx, id string) (workloadRestartRecord, error) {
	var intent workloadRestartRecord
	var versionObservedAt sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT i.uid,i.namespace,i.kind,i.name,i.generation,i.replicas,i.admission_snapshot_id::text,
		COALESCE(i.admission_cluster_version,''),i.admission_version_observed_at,o.credential_revision,o.ownership_revision,
		o.scope_id,i.observation_reviewer,i.observation_membership_revision,i.observation_credential_revision
		FROM cmp_workload_restart_intents AS i JOIN cmp_instance_operations AS o USING(operation_id) WHERE i.operation_id=$1`, id).
		Scan(&intent.UID, &intent.Namespace, &intent.Kind, &intent.Name, &intent.Generation, &intent.Replicas, &intent.Snapshot,
			&intent.KubernetesVersion, &versionObservedAt, &intent.CredentialRevision, &intent.OwnershipRevision,
			&intent.scopeID, &intent.observer.principal, &intent.observer.membership, &intent.observer.credential)
	if versionObservedAt.Valid {
		intent.VersionObservedAt = versionObservedAt.Time.UTC()
	}
	return intent, err
}

func checkWorkloadRestart(ctx context.Context, tx *sql.Tx, w *work) (inventory.MutationTarget, error) {
	intent, err := readWorkloadRestartIntent(ctx, tx, w.ID)
	if err != nil {
		return inventory.MutationTarget{}, err
	}
	w.WorkloadRestartIntent = &intent.WorkloadRestartIntent
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, intent.scopeID, intent.observer, provider.KubernetesCluster)
	if err != nil {
		return inventory.MutationTarget{}, err
	}
	if !intent.Valid() || !provider.SupportsWorkloadOperations(target.Provider) {
		return inventory.MutationTarget{}, identity.ErrAccountStale
	}
	if beforeWrite {
		item, err := inventory.WorkloadScaleTarget(ctx, tx, target, w.AssetID, "", intent.WorkloadScaleTarget)
		if err != nil {
			return inventory.MutationTarget{}, err
		}
		if item.Generation != intent.Generation || item.Desired == nil || *item.Desired != intent.Replicas {
			return inventory.MutationTarget{}, identity.ErrAccountStale
		}
		if intent.KubernetesVersion != "" {
			version, err := inventory.ReadWorkloadScaleClusterVersion(ctx, tx, target, w.AssetID)
			if err != nil {
				return inventory.MutationTarget{}, err
			}
			if version.Version != intent.KubernetesVersion {
				return inventory.MutationTarget{}, identity.ErrAccountStale
			}
		}
	}
	return target, nil
}
