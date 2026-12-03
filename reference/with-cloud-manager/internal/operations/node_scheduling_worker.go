package operations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type ConnectNodeScheduler func(context.Context, identity.CloudAccountBinding, string, string, bool) (provider.NodeScheduler, error)

func (s Store) WithNodeScheduler(connect ConnectNodeScheduler) Store {
	s.connectNodeScheduler = connect
	return s
}

func (s Store) processNodeScheduling(ctx context.Context, task mq.Task, w work) (bool, error) {
	if s.connectNodeScheduler == nil {
		return false, s.endUnavailable(ctx, task, w)
	}
	dispatch := w.Status == "queued"
	client, err := s.connectNodeScheduler(ctx, w.binding, w.Region, w.AssetID, dispatch)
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
	intent := w.NodeSchedulingIntent
	change := intent.NodeSchedulingChange
	if dispatch {
		apply, err := client.PrepareNodeScheduling(ctx, change, provider.NodeSchedulingDispatch{
			OperationID: w.ID, KubernetesVersion: intent.KubernetesVersion,
			BeforeWrite: func(ctx context.Context) error { return s.authorizeOperationWrite(ctx, task, w) },
		})
		return s.dispatchSingleMutation(ctx, task, w, apply, err, "node_scheduling")
	}
	if w.Status == "applying" {
		if err := s.transition(ctx, task, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	result, err := client.ObserveNodeScheduling(ctx, change, w.ID)
	if readErr := s.blockedSiteOperationRead(w); readErr != nil {
		return false, readErr
	}
	if err == nil && result == provider.ActionSucceeded {
		return false, s.confirmNodeScheduling(ctx, task, w)
	}
	if task.Attempts >= task.MaxAttempts || (err != nil && !remotePreflightRetryable(err)) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "node_scheduling_requires_evidence", "")
	}
	return true, nil
}

func (s Store) confirmNodeScheduling(ctx context.Context, task mq.Task, w work) error {
	err := s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: NodeSchedulingObserved}, func(ctx context.Context, tx *sql.Tx) error {
		if err := checkNodeScheduling(ctx, tx, &w); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", NodeSchedulingObserved, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}
