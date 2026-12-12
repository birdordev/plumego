package localruntime

import (
	"context"
	"database/sql"

	"with-cloud-manager/app/delivery"
)

func (p OperationPlan) validProtectedGatewayRetirement() bool {
	if !validLabel.MatchString(p.Version) || !validSHA(p.ArtifactSHA256) || !validSHA(p.BaselineSHA256) ||
		p.Source != "" || p.Resource != "" || p.Generation != "" || p.Origin != "" || p.Size != 0 {
		return false
	}
	if _, err := delivery.ParseGatewayRetirementManifest(p.Manifest); err != nil {
		return false
	}
	return p.SHA256 == delivery.GatewayRetirementFingerprint(p.Target, p.Version, p.ArtifactSHA256, p.BaselineSHA256, p.Manifest)
}

func checkGatewayProtectionDeadline(ctx context.Context, tx *sql.Tx, p OperationPlan) error {
	manifest, err := delivery.ParseGatewayRetirementManifest(p.Manifest)
	if err != nil {
		return ErrInvalid
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, "SELECT $1::timestamptz>statement_timestamp()", manifest.ProtectUntil).Scan(&pending); err != nil {
		return err
	}
	if !pending {
		return ErrConflict
	}
	return nil
}
