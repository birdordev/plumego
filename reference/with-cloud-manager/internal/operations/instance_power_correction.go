package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const PowerCorrectionMigration = "0194_instance_power_corrections"
const powerCorrectionTopic = "cmp.instance.power-correction.v1"

type PowerCorrectionInput struct {
	Account         string    `json:"account"`
	Region          string    `json:"region"`
	AssetID         string    `json:"asset_id"`
	DesiredRevision int64     `json:"desired_revision,string"`
	DesiredState    string    `json:"desired_state"`
	ObservedAt      time.Time `json:"observed_at"`
}

type PowerCorrectionIntent struct {
	DesiredRevision int64     `json:"desired_revision,string"`
	DesiredState    string    `json:"desired_state"`
	ObservedState   string    `json:"observed_state"`
	ObservedAt      time.Time `json:"observed_at"`
	Source          string    `json:"source"`
}

func (s Store) SubmitPowerCorrection(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input PowerCorrectionInput) (Operation, error) {
	action := correctionAction(input.DesiredState)
	if action == "" || input.DesiredRevision < 1 || input.ObservedAt.IsZero() {
		return Operation{}, ErrInvalid
	}
	input.ObservedAt = input.ObservedAt.UTC()
	data, err := json.Marshal(struct {
		PowerCorrectionInput
		OwnershipRevision int64
	}{input, revision})
	if err != nil {
		return Operation{}, ErrInvalid
	}
	digest := sha256.Sum256(append([]byte("power-correction\x00"), data...))
	return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.Instance, input.Account, input.Region, input.AssetID,
		action, "", digest, func(ctx context.Context, tx *sql.Tx, actor identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
			if !publicCloudProvider(target.Provider) {
				return nil, ErrInvalid
			}
			if err := checkInstanceMutationProtection(ctx, tx, target.ScopeID, input.AssetID, action); err != nil {
				return nil, err
			}
			power, err := inventory.ReadInstancePowerReport(ctx, tx, actor, inventory.InstancePowerTarget{
				Account: input.Account, Region: input.Region, ID: input.AssetID,
			})
			if err != nil {
				return nil, err
			}
			if power.Spec.Revision != input.DesiredRevision || power.Spec.State != input.DesiredState ||
				!power.Observation.At.Equal(input.ObservedAt) || power.Assessment != "drifted" {
				return nil, identity.ErrAccountStale
			}
			return func(id string) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_instance_power_corrections
					(operation_id,desired_revision,desired_state,observed_state,observed_at,observation_source)
					VALUES ($1,$2,$3,$4,$5,$6)`, id, power.Spec.Revision, power.Spec.State,
					power.Observation.State, power.Observation.At, power.Observation.Source)
				return err
			}, nil
		})
}

func correctionAction(state string) string {
	switch state {
	case "running":
		return "start"
	case "stopped":
		return "stop"
	default:
		return ""
	}
}

func readPowerCorrection(ctx context.Context, tx *sql.Tx, op *Operation) error {
	if op.ResourceKind != provider.Instance || (op.Action != "start" && op.Action != "stop") {
		return nil
	}
	var intent PowerCorrectionIntent
	err := tx.QueryRowContext(ctx, `SELECT desired_revision,desired_state,observed_state,observed_at,observation_source
		FROM cmp_instance_power_corrections WHERE operation_id=$1`, op.ID).
		Scan(&intent.DesiredRevision, &intent.DesiredState, &intent.ObservedState, &intent.ObservedAt, &intent.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	op.PowerCorrectionIntent = &intent
	return nil
}

func checkPowerCorrectionFence(ctx context.Context, tx *sql.Tx, w *work) error {
	if err := readPowerCorrection(ctx, tx, &w.Operation); err != nil {
		return err
	}
	intent := w.PowerCorrectionIntent
	if intent == nil {
		if w.queueTopic == powerCorrectionTopic {
			return identity.ErrForbidden
		}
		return nil
	}
	if (w.queueTopic != "" && w.queueTopic != powerCorrectionTopic) || w.Action != correctionAction(intent.DesiredState) {
		return identity.ErrForbidden
	}
	if w.Status == "queued" {
		if err := checkDispatchApproval(ctx, tx, w, true); err != nil {
			return err
		}
	}
	report, err := inventory.ReadInstancePowerReport(ctx, tx, w.actor, inventory.InstancePowerTarget{
		Account: w.Account, Region: w.Region, ID: w.AssetID,
	})
	if err != nil {
		return err
	}
	if report.Spec.Revision != intent.DesiredRevision || report.Spec.State != intent.DesiredState ||
		report.OwnershipRevision != w.ownership || report.Observation.At.Before(intent.ObservedAt) ||
		(report.Assessment != "drifted" && report.Assessment != "aligned") {
		return identity.ErrAccountStale
	}
	return nil
}
