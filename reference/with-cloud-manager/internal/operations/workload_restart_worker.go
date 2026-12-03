package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type ConnectWorkloadRestarter func(context.Context, identity.CloudAccountBinding, string, string, bool) (provider.WorkloadRestarter, error)

func (s Store) WithWorkloadRestarter(connect ConnectWorkloadRestarter) Store {
	s.connectWorkloadRestarter = connect
	return s
}

func (s Store) processWorkloadRestart(ctx context.Context, task mq.Task, w work) (bool, error) {
	if s.connectWorkloadRestarter == nil {
		return false, s.endUnavailable(ctx, task, w)
	}
	client, err := s.connectWorkloadRestarter(ctx, w.binding, w.Region, w.AssetID, w.Status == "queued")
	if err != nil {
		if errors.Is(err, identity.ErrForbidden) || provider.IsFailure(err, provider.Unsupported) || task.Attempts >= task.MaxAttempts {
			return false, s.endUnavailable(ctx, task, w)
		}
		return true, nil
	}
	defer client.CloseIdleConnections()
	if err := s.configureSiteOperationRead(task, w, w.Status == "queued", client); err != nil {
		return false, s.endUnavailable(ctx, task, w)
	}
	change := w.WorkloadRestartIntent.WorkloadRestartChange
	if w.Status == "queued" {
		apply, err := client.PrepareWorkloadRestart(ctx, change, w.ID, s.workloadDispatch(task, w, w.WorkloadRestartIntent.KubernetesVersion))
		return s.dispatchSingleMutation(ctx, task, w, apply, err, "workload_restart")
	}
	if w.Status == "applying" {
		if err := s.transition(ctx, task, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	started, err := s.dbTime(ctx)
	if err != nil {
		return false, err
	}
	result, err := client.ObserveWorkloadRestart(ctx, change, w.ID)
	if readErr := s.blockedSiteOperationRead(w); readErr != nil {
		return false, readErr
	}
	if deferred, err := s.deferThrottledWorkload(ctx, task, w, err); deferred {
		return false, err
	}
	if err == nil && result == provider.ActionSucceeded {
		return false, s.confirmWorkloadRestart(ctx, task, w, started)
	}
	if task.Attempts >= task.MaxAttempts || (err != nil && !remotePreflightRetryable(err)) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "workload_restart_requires_evidence", "")
	}
	return true, nil
}

func (s Store) confirmWorkloadRestart(ctx context.Context, task mq.Task, w work, readStarted time.Time) error {
	const reason = WorkloadRestartConverged
	err := s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		target, err := checkWorkloadRestart(ctx, tx, &w)
		if err != nil {
			return err
		}
		if err := inventory.RecordWorkloadRestart(ctx, tx, target, w.AssetID, w.WorkloadRestartIntent.WorkloadRestartChange, readStarted); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", reason, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}
