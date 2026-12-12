package localruntime

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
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

func (p OperationPlan) retirementCatalogBound() bool {
	return p.retirementCatalogGeneration() != ""
}

func (p OperationPlan) retirementCatalogGeneration() string {
	if p.Kind != "site-gateway" || p.Action != "retire" || p.Manifest == "" {
		return ""
	}
	manifest, err := delivery.ParseGatewayRetirementManifest(p.Manifest)
	if err != nil {
		return ""
	}
	return manifest.CatalogGeneration
}

func checkRetirementCatalogRows(rows *sql.Rows, generation string) (retErr error) {
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		manifest, err := delivery.ParseGatewayRetirementManifest(raw)
		if err != nil {
			return err
		}
		if manifest.CatalogGeneration != "" && manifest.CatalogGeneration != generation {
			return ErrConflict
		}
	}
	return rows.Err()
}

func checkRetirementCatalogCurrent(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, p OperationPlan) error {
	manifest, err := delivery.ParseGatewayRetirementManifest(p.Manifest)
	if err != nil {
		return ErrInvalid
	}
	targets, err := retirementPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if !matchesRetirementTarget(targets[p.Target+"/"+p.Version], manifest) {
		return ErrConflict
	}
	return nil
}
