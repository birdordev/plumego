package operations

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const RedfishPowerEvidenceMigration = "0319_redfish_power_evidence"
const RedfishPXEEvidenceMigration = "0320_redfish_pxe_evidence"

type BareMetalChangeAdmission struct {
	Handoff               *BareMetalChangeHandoff `json:"handoff,omitempty"`
	CredentialRevision    int64                   `json:"credential_revision,string"`
	OwnershipRevision     int64                   `json:"ownership_revision,string"`
	CurrentRemoteIdentity string                  `json:"current_remote_identity,omitempty"`
	IndependentlyApproved bool                    `json:"independently_approved"`
	DeploymentBoot        bool                    `json:"deployment_boot"`
}

func readBareMetalChangeAdmission(ctx context.Context, tx *sql.Tx, actor identity.Scope, op *Operation) error {
	pxe := bareMetalPXEAction(op.Action)
	if op.ResourceKind != provider.BareMetal || (!pxe && op.Action != powerOnBareMetal && op.Action != shutdownBareMetal) {
		return nil
	}
	var admission BareMetalChangeAdmission
	err := tx.QueryRowContext(ctx, `SELECT o.credential_revision,o.ownership_revision,
		CASE WHEN a.provider='redfish' AND a.credential_revision=o.credential_revision
			AND a.mode IN ('read_only','write_enabled') THEN COALESCE(a.remote_identity,'') ELSE '' END,
		EXISTS (SELECT 1 FROM cmp_instance_operation_approvals AS approval WHERE approval.operation_id=o.operation_id
			AND approval.decision='approve' AND approval.reviewer_id<>o.principal_id),
		EXISTS (SELECT 1 FROM cmp_bare_metal_deployments AS d WHERE d.boot_operation=o.operation_id)
		FROM cmp_instance_operations AS o LEFT JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		WHERE o.operation_id=$1`, op.ID).
		Scan(&admission.CredentialRevision, &admission.OwnershipRevision, &admission.CurrentRemoteIdentity,
			&admission.IndependentlyApproved, &admission.DeploymentBoot)
	if err != nil {
		return err
	}
	if admission.CurrentRemoteIdentity != "" {
		current, err := inventory.ReadBareMetalTarget(ctx, tx, actor, op.Account, op.Region, op.AssetID)
		switch {
		case errors.Is(err, identity.ErrForbidden), errors.Is(err, sql.ErrNoRows):
			admission.CurrentRemoteIdentity = ""
		case err != nil:
			return err
		case current.OwnershipRevision != admission.OwnershipRevision:
			admission.CurrentRemoteIdentity = ""
		}
	}
	if admission.CurrentRemoteIdentity == "" && op.Status == "succeeded" {
		admission.Handoff, err = readBareMetalHandoff(ctx, tx, actor, op.ID)
		if err != nil {
			return err
		}
	}
	if pxe {
		op.BareMetalPXEAdmission = &admission
	} else {
		op.BareMetalPowerAdmission = &admission
	}
	return nil
}
