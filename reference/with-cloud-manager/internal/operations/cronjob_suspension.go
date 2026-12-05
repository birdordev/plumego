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

const setCronJobSuspension = "set-cronjob-suspension"
const cronJobSuspensionTopic = "cmp.kubernetes.cronjob-suspension.v1"
const CronJobSuspensionMigration = "0352_kubernetes_cronjob_suspension"

const CronJobSuspensionObserved = "cronjob_suspension_observed"

type CronJobSuspensionInput struct {
	Account   string `json:"account"`
	Region    string `json:"region"`
	AssetID   string `json:"asset_id"`
	Snapshot  string `json:"snapshot"`
	UID       string `json:"uid"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Suspended *bool  `json:"suspended"`
}

type CronJobSuspensionIntent struct {
	provider.CronJobSuspensionChange
	Snapshot           string    `json:"snapshot"`
	OwnershipRevision  int64     `json:"ownership_revision,string"`
	CredentialRevision int64     `json:"credential_revision,string"`
	KubernetesVersion  string    `json:"kubernetes_version"`
	VersionObservedAt  time.Time `json:"version_observed_at"`
}

func (s Store) SubmitCronJobSuspension(ctx context.Context, token string, scope identity.Scope, key string,
	revision int64, input CronJobSuspensionInput,
) (Operation, error) {
	if input.Suspended == nil || input.Snapshot == "" || !provider.ValidWorkloadUID(input.UID) ||
		!provider.ValidWorkloadNamespace(input.Namespace) || !provider.ValidWorkloadName(input.Name) {
		return Operation{}, ErrInvalid
	}
	body, err := json.Marshal(struct {
		CronJobSuspensionInput
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, err
	}
	digest := sha256.Sum256(append([]byte(setCronJobSuspension+"\x00"), body...))
	change := provider.CronJobSuspensionChange{UID: input.UID, Namespace: input.Namespace, Name: input.Name, Suspended: *input.Suspended}
	return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.KubernetesCluster, input.Account, input.Region,
		input.AssetID, setCronJobSuspension, "", digest,
		func(ctx context.Context, tx *sql.Tx, actor identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
			if err := inventory.CheckKubernetesSiteOwner(ctx, tx, target, actor.Project); err != nil {
				return nil, err
			}
			generation, err := inventory.ReadCronJobSuspensionTarget(ctx, tx, target, input.AssetID, input.Snapshot, change)
			if err != nil {
				return nil, err
			}
			change.Generation = generation
			if !change.Valid() {
				return nil, identity.ErrAccountStale
			}
			version, err := readWorkloadAdmissionVersion(ctx, tx, target, input.AssetID)
			if err != nil {
				return nil, err
			}
			return func(id string) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_cronjob_suspension_intents
					(operation_id,uid,namespace,name,generation,suspended,admission_snapshot_id,admission_cluster_version,admission_version_observed_at)
					VALUES ($1,$2,$3,$4,$5,$6,$7::uuid,$8,$9)`, id, change.UID, change.Namespace, change.Name, change.Generation,
					change.Suspended, input.Snapshot, version.Version, version.ObservedAt)
				return err
			}, nil
		})
}

type cronJobSuspensionRecord struct {
	CronJobSuspensionIntent
	scopeID  int64
	observer creationObserver
}

func readCronJobSuspensionIntent(ctx context.Context, tx *sql.Tx, id string) (cronJobSuspensionRecord, error) {
	var intent cronJobSuspensionRecord
	err := tx.QueryRowContext(ctx, `SELECT i.uid,i.namespace,i.name,i.generation,i.suspended,i.admission_snapshot_id::text,
		i.admission_cluster_version,i.admission_version_observed_at,o.scope_id,o.ownership_revision,o.credential_revision,i.observation_reviewer,
		i.observation_membership_revision,i.observation_credential_revision
		FROM cmp_cronjob_suspension_intents AS i JOIN cmp_instance_operations AS o USING(operation_id) WHERE i.operation_id=$1`, id).
		Scan(&intent.UID, &intent.Namespace, &intent.Name, &intent.Generation, &intent.Suspended, &intent.Snapshot,
			&intent.KubernetesVersion, &intent.VersionObservedAt, &intent.scopeID, &intent.OwnershipRevision, &intent.CredentialRevision,
			&intent.observer.principal, &intent.observer.membership, &intent.observer.credential)
	intent.VersionObservedAt = intent.VersionObservedAt.UTC()
	return intent, err
}

func checkCronJobSuspension(ctx context.Context, tx *sql.Tx, w *work) error {
	intent, err := readCronJobSuspensionIntent(ctx, tx, w.ID)
	if err != nil {
		return err
	}
	w.CronJobSuspensionIntent = &intent.CronJobSuspensionIntent
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, intent.scopeID, intent.observer, provider.KubernetesCluster)
	if err != nil {
		return err
	}
	if err := inventory.CheckKubernetesSiteOwner(ctx, tx, target, w.actor.Project); err != nil {
		return err
	}
	if !intent.Valid() || !provider.ValidKubernetesGitVersion(intent.KubernetesVersion) {
		return identity.ErrAccountStale
	}
	if !beforeWrite {
		return nil
	}
	generation, err := inventory.ReadCronJobSuspensionTarget(ctx, tx, target, w.AssetID, "", intent.CronJobSuspensionChange)
	if err != nil {
		return err
	}
	if generation != intent.Generation {
		return identity.ErrAccountStale
	}
	return checkWorkloadAdmissionVersion(ctx, tx, target, w.AssetID, intent.KubernetesVersion)
}
