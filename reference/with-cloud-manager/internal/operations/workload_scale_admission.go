package operations

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/provider"
)

const WorkloadScaleAdmissionMigration = "0264_workload_scale_admission"

type WorkloadScaleAdmission struct {
	Snapshot           string `json:"snapshot"`
	KubernetesVersion  string `json:"kubernetes_version,omitempty"`
	CredentialRevision int64  `json:"credential_revision"`
	OwnershipRevision  int64  `json:"ownership_revision"`
}

func readWorkloadScaleAdmission(ctx context.Context, tx *sql.Tx, op *Operation) error {
	var change provider.WorkloadScaleChange
	var admission WorkloadScaleAdmission
	if err := tx.QueryRowContext(ctx, `SELECT i.uid,i.namespace,i.kind,i.name,i.current_replicas,i.replicas,
		COALESCE(i.admission_snapshot_id::text,''),COALESCE(i.admission_cluster_version,''),o.credential_revision,o.ownership_revision
		FROM cmp_workload_scale_intents AS i JOIN cmp_instance_operations AS o USING(operation_id) WHERE i.operation_id=$1`, op.ID).
		Scan(&change.UID, &change.Namespace, &change.Kind, &change.Name, &change.Current, &change.Desired,
			&admission.Snapshot, &admission.KubernetesVersion, &admission.CredentialRevision, &admission.OwnershipRevision); err != nil {
		return err
	}
	op.WorkloadScaleIntent = &change
	if admission.Snapshot != "" {
		op.WorkloadScaleAdmission = &admission
	}
	return nil
}
