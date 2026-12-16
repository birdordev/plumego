package localruntime

import (
	"context"
	"errors"
	"os"

	"with-cloud-manager/app/delivery"
)

func nativeReclaimCancelOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool,
	gate operationGate,
) (string, bool, *delivery.NativeLNMPReclaimObservation, error) {
	plan := op.Plan
	if !plan.validNativeReclaimCancel() {
		return "", false, nil, operationError("lnmp_reclaim_cancel_plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return nativeReclaimCancelNotDispatched, false, nil, nil
	}
	var readErr error
	for _, repo := range cfg.NativeLNMPReclaimRepositories {
		observation, err := delivery.ObserveNativeLNMPReclaim(ctx, repo, plan.Source, plan.ArtifactSHA256)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			readErr = errors.Join(readErr, err)
			continue
		}
		if !plan.matchesReclaimObservation(observation) {
			return "", false, nil, operationError("lnmp_reclaim_cancel_target", ErrConflict)
		}
		if observation.State == "reclaimed" || observation.State == "reclaiming" {
			return nativeReclaimCancelTooLate, false, nil, nil
		}
		if !execute {
			if observation.State == "cancelled" {
				return nativeReclaimCancelled, false, &observation, nil
			}
			return "", false, nil, operationError("lnmp_reclaim_cancel_observe", ErrConflict)
		}
		dispatched := false
		_, err = delivery.CancelApprovedNativeLNMPReclaim(ctx, repo, observation, func(ctx context.Context) error {
			if err := gate(ctx); err != nil {
				return err
			}
			dispatched = true
			return nil
		})
		if err != nil {
			if errors.Is(err, delivery.ErrNativeLNMPReclaimStarted) {
				return nativeReclaimCancelTooLate, dispatched, nil, nil
			}
			return "", dispatched, nil, operationError("lnmp_reclaim_cancel", err)
		}
		observation, err = delivery.ObserveNativeLNMPReclaim(ctx, repo, plan.Source, plan.ArtifactSHA256)
		if err != nil || observation.State != "cancelled" || !plan.matchesReclaimObservation(observation) {
			return "", dispatched, nil, operationError("lnmp_reclaim_cancel_observe", errors.Join(err, ErrConflict))
		}
		return nativeReclaimCancelled, dispatched, &observation, nil
	}
	return "", false, nil, operationError("lnmp_reclaim_cancel_target", errors.Join(ErrMissing, readErr))
}
