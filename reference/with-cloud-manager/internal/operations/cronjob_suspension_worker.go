package operations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type ConnectCronJobSuspender func(context.Context, identity.CloudAccountBinding, string, string, bool) (provider.CronJobSuspender, error)

func (s Store) WithCronJobSuspender(connect ConnectCronJobSuspender) Store {
	s.connectCronJobSuspender = connect
	return s
}

func (s Store) processCronJobSuspension(ctx context.Context, task mq.Task, w work) (bool, error) {
	if s.connectCronJobSuspender == nil {
		return false, s.endUnavailable(ctx, task, w)
	}
	dispatch := w.Status == "queued"
	client, err := s.connectCronJobSuspender(ctx, w.binding, w.Region, w.AssetID, dispatch)
	if err != nil {
		if errors.Is(err, identity.ErrForbidden) || provider.IsFailure(err, provider.Unsupported) || task.Attempts >= task.MaxAttempts {
			return false, s.endUnavailable(ctx, task, w)
		}
		return true, nil
	}
	defer client.CloseIdleConnections()
	if err := s.configureSiteOperationRead(task, w, dispatch, client); err != nil {
		return false, s.endUnavailable(ctx, task, w)
	}
	intent := w.CronJobSuspensionIntent
	change := intent.CronJobSuspensionChange
	if dispatch {
		apply, err := client.PrepareCronJobSuspension(ctx, change, w.ID, s.workloadDispatch(task, w, intent.KubernetesVersion))
		return s.dispatchSingleMutation(ctx, task, w, apply, err, "cronjob_suspension")
	}
	if w.Status == "applying" {
		if err := s.transition(ctx, task, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	result, err := client.ObserveCronJobSuspension(ctx, change, w.ID)
	if readErr := s.blockedSiteOperationRead(w); readErr != nil {
		return false, readErr
	}
	if deferred, err := s.deferThrottledWorkload(ctx, task, w, err); deferred {
		return false, err
	}
	if err == nil && result == provider.ActionSucceeded {
		return false, s.confirmCronJobSuspension(ctx, task, w)
	}
	if task.Attempts >= task.MaxAttempts || (err != nil && !remotePreflightRetryable(err)) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "cronjob_suspension_requires_evidence", "")
	}
	return true, nil
}

func (s Store) confirmCronJobSuspension(ctx context.Context, task mq.Task, w work) error {
	const reason = "cronjob_suspension_observed"
	err := s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		prepared := w.CronJobSuspensionIntent
		if err := checkCronJobSuspension(ctx, tx, &w); err != nil {
			return err
		}
		if *w.CronJobSuspensionIntent != *prepared {
			return ErrConflict
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", reason, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}
