package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type singleMutationReceipt struct {
	requestID        string
	persist          func(context.Context, *sql.Tx) error
	withoutRequestID bool
	observeNotBefore time.Time
}

func (s Store) dispatchSingleMutation(ctx context.Context, task mq.Task, w work, apply func(context.Context) (string, error), err error, reason string) (bool, error) {
	var send func(context.Context) (singleMutationReceipt, error)
	if apply != nil {
		send = func(ctx context.Context) (singleMutationReceipt, error) {
			id, err := apply(ctx)
			return singleMutationReceipt{requestID: id}, err
		}
	}
	return s.dispatchSingleMutationReceipt(ctx, task, w, send, err, reason)
}

func (s Store) dispatchSingleMutationReceipt(ctx context.Context, task mq.Task, w work, apply func(context.Context) (singleMutationReceipt, error), err error, reason string) (bool, error) {
	if readErr := s.blockedSiteOperationRead(w); readErr != nil {
		return false, readErr
	}
	if deferred, err := s.deferThrottledWorkload(ctx, task, w, err); deferred {
		return false, err
	}
	switch {
	case provider.IsFailure(err, provider.DeletionBlocked) || provider.IsFailure(err, provider.PreconditionFailed):
		return false, s.transition(ctx, task, w.Status, "failed", reason+"_preconditions_unconfirmed", "")
	case provider.IsFailure(err, provider.DeletionDisabled) || provider.IsFailure(err, provider.Unsupported):
		return false, s.transition(ctx, task, w.Status, "failed", reason+"_disabled", "")
	case provider.IsFailure(err, provider.InvalidResponse) || provider.IsFailure(err, provider.Unauthorized):
		return false, s.transition(ctx, task, w.Status, "failed", reason+"_preflight_unavailable", "")
	case err != nil || apply == nil:
		if task.Attempts >= task.MaxAttempts {
			return false, s.transition(ctx, task, w.Status, "failed", reason+"_preflight_unavailable", "")
		}
		return true, nil
	}
	armed, err := s.prepareMutation(ctx, task, dispatchEvidence{
		resizePreviousRequest: w.resizePreviousRequest, resizeAuditMarker: w.resizeAuditMarker,
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return false, s.endUnavailable(ctx, task, armed)
	}
	if err != nil {
		return false, err
	}
	if armed.Status != "applying" {
		return false, mq.ErrLeaseLost
	}
	if blocked, err := s.rejectStalePublicCloudDispatch(ctx, task, w); blocked {
		return false, err
	}
	receipt, callErr := apply(ctx)
	if handled, err := s.finishRedfishFinalReadDeferral(ctx, task, armed, callErr); handled {
		return false, err
	}
	if deferred, err := s.deferThrottledWorkload(ctx, task, armed, callErr); deferred {
		return false, err
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountingTimeout)
	defer cancel()
	if readErr := s.blockedSiteOperationRead(w); readErr != nil {
		if errors.Is(readErr, mq.ErrLeaseLost) {
			return false, readErr
		}
		// A denied GET ends preparation before the client can send the mutation.
		s.readBudget.blocked = nil
		return false, s.transition(cleanup, task, "applying", "failed", "dispatch_unavailable", "")
	}
	if errors.Is(callErr, errOperationWriteDenied) {
		return false, s.transition(cleanup, task, "applying", "failed", "dispatch_unavailable", "")
	}
	if w.Action == scaleWorkload && (provider.IsFailure(callErr, provider.PreconditionFailed) || provider.IsFailure(callErr, provider.Unauthorized)) {
		return false, s.transition(cleanup, task, "applying", "failed", "workload_scale_rejected", "")
	}
	if w.Action == restartWorkload && (provider.IsFailure(callErr, provider.PreconditionFailed) || provider.IsFailure(callErr, provider.Unauthorized)) {
		return false, s.transition(cleanup, task, "applying", "failed", "workload_restart_rejected", "")
	}
	if w.Action == setCronJobSuspension && (provider.IsFailure(callErr, provider.PreconditionFailed) || provider.IsFailure(callErr, provider.Unauthorized)) {
		return false, s.transition(cleanup, task, "applying", "failed", "cronjob_suspension_rejected", "")
	}
	if w.Action == setNodeScheduling && (provider.IsFailure(callErr, provider.PreconditionFailed) ||
		provider.IsFailure(callErr, provider.Unauthorized) || provider.IsFailure(callErr, provider.Throttled)) {
		return false, s.transition(cleanup, task, "applying", "failed", "node_scheduling_rejected", "")
	}
	if w.bareMetalDeployment && provider.IsFailure(callErr, provider.PreconditionFailed) {
		return false, s.transition(cleanup, task, "applying", "failed", "bare_metal_deployment_preconditions_unconfirmed", "")
	}
	reason = "provider_accepted"
	switch {
	case bareMetalPXEAction(w.Action) && provider.IsFailure(callErr, provider.BootOverrideAlreadyInState):
		reason = "boot_override_already_in_state"
	case bareMetalPXEAction(w.Action) && callErr != nil && !provider.IsFailure(callErr, provider.OutcomeUnknown):
		reason = "boot_override_not_applied"
	case callErr != nil:
		reason = "submission_outcome_unknown"
	}
	if callErr == nil && !receipt.observeNotBefore.IsZero() {
		return false, s.recordRedfishAcceptance(cleanup, task, receipt.observeNotBefore)
	}
	if callErr != nil || receipt.persist == nil {
		return true, s.transition(cleanup, task, "applying", "observing", reason, receipt.requestID)
	}
	requestID := receipt.requestID
	if !requestIDPattern.MatchString(requestID) && (!receipt.withoutRequestID || requestID != "") {
		return true, s.transition(cleanup, task, "applying", "observing", "submission_outcome_unknown", "")
	}
	return true, s.recordWorkerResult(cleanup, task, workerResult{status: "observing", reason: reason, requestID: requestID}, func(ctx context.Context, tx *sql.Tx) error {
		if err := receipt.persist(ctx, tx); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, "applying", "observing", reason, requestID)
	})
}
