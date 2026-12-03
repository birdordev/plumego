package app

import (
	"context"
	"database/sql"
	"errors"
	"io"

	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func runNodeSchedulingEvidence(ctx context.Context, db *sql.DB, args []string, token, profile string, input io.Reader, output io.Writer) error {
	var workloads operations.NodeRecoveryWorkloads
	if len(args) == 5 {
		var err error
		workloads, err = readNodeRecoveryWorkloads(input)
		if err != nil {
			return err
		}
	}
	return cloud.RunNodeSchedulingEvidence(ctx, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
		token, profile, args[3], workloads, output)
}

func readNodeRecoveryWorkloads(input io.Reader) (operations.NodeRecoveryWorkloads, error) {
	const maxInput = 16 << 10
	var manifest struct {
		Workloads operations.NodeRecoveryWorkloads `json:"workloads"`
	}
	raw, err := io.ReadAll(io.LimitReader(input, maxInput+1))
	if err != nil || len(raw) > maxInput || !models.DecodeUniqueJSONObject(raw, &manifest, true) ||
		manifest.Workloads == nil || !manifest.Workloads.Valid() {
		return nil, errors.New("invalid node recovery workloads")
	}
	return manifest.Workloads, nil
}
