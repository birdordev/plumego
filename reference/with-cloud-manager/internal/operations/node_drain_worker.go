package operations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type ConnectNodeDrainer func(context.Context, identity.CloudAccountBinding, string, string, bool) (provider.PodEvictor, error)

func (s Store) WithNodeDrainer(connect ConnectNodeDrainer) Store {
	s.connectNodeDrainer = connect
	return s
}

func (s Store) processNodeDrain(ctx context.Context, task mq.Task, w work) (bool, error) {
	if s.connectNodeDrainer == nil {
		return false, s.endUnavailable(ctx, task, w)
	}
	plan, step, err := s.loadNodeDrainWork(ctx, task)
	if err != nil {
		return false, err
	}
	dispatch := step.Phase == "pending" && !s.observationOnly && plan.observer.principal == ""
	client, err := s.connectNodeDrainer(ctx, w.binding, w.Region, w.AssetID, dispatch)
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
	switch {
	case step.Ordinal == 0:
		return s.confirmNodeDrain(ctx, task, w, plan, client)
	case dispatch:
		return s.dispatchNodeDrainStep(ctx, task, w, plan, step, client)
	default:
		return s.observeNodeDrainStep(ctx, task, w, plan, step, client, step.Phase == "armed")
	}
}

func (s Store) loadNodeDrainWork(ctx context.Context, task mq.Task) (nodeDrainRecord, NodeDrainStep, error) {
	var plan nodeDrainRecord
	var step NodeDrainStep
	err := s.withLease(ctx, task, func(tx *sql.Tx) error {
		var err error
		plan, err = readNodeDrainIntent(ctx, tx, task.ID, false)
		if err != nil {
			return err
		}
		if !plan.verified {
			plan.Steps, err = readNodeDrainSteps(ctx, tx, task.ID)
			if err != nil {
				return err
			}
		}
		var armedAt sql.NullTime
		err = tx.QueryRowContext(ctx, `SELECT ordinal,namespace,pod_name,pod_uid,storage_fingerprint,phase,sends,last_armed_at
			FROM cmp_node_drain_steps WHERE operation_id=$1 AND phase<>'absent' ORDER BY ordinal LIMIT 1`, task.ID).
			Scan(&step.Ordinal, &step.Namespace, &step.Name, &step.UID, &step.StorageFingerprint, &step.Phase, &step.Sends, &armedAt)
		step.ArmedAt = armedAt.Time.UTC()
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return plan, step, err
}

func (s Store) dispatchNodeDrainStep(ctx context.Context, task mq.Task, w work, plan nodeDrainRecord, step NodeDrainStep, client provider.PodEvictor) (bool, error) {
	if step.Sends >= maxNodeDrainSends {
		return false, s.stopNodeDrain(ctx, task, w, "node_drain_eviction_wait_exhausted")
	}
	if !plan.verified {
		live, err := client.PreviewNodeDrain(ctx, plan.NodeDrainTarget)
		if err != nil {
			return s.retryNodeDrainRead(ctx, task, w, err)
		}
		if !matchesNodeDrainPlan(plan, live) {
			return false, s.stopNodeDrain(ctx, task, w, "node_drain_plan_changed")
		}
	}
	target := step.target(plan.NodeDrainTarget)
	target.KubernetesVersion = plan.KubernetesVersion
	send, err := client.PreparePodEviction(ctx, target, func(ctx context.Context) error {
		return s.authorizeNodeDrainWrite(ctx, task, w, plan, step)
	})
	if readErr := s.blockedSiteOperationRead(w); readErr != nil {
		return false, readErr
	}
	switch {
	case provider.IsFailure(err, provider.Absent) || provider.IsFailure(err, provider.PreconditionFailed):
		if plan.verified {
			return s.observeNodeDrainStep(ctx, task, w, plan, step, client, false)
		}
		return false, s.stopNodeDrain(ctx, task, w, "node_drain_plan_changed")
	case err != nil:
		return s.retryNodeDrainRead(ctx, task, w, err)
	}
	armed, err := s.armNodeDrainStep(ctx, task, w, plan, step)
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return false, s.endUnavailable(ctx, task, w)
	}
	if err != nil {
		return false, err
	}
	if s.meterSiteReads {
		s.readBudget.dispatchArmed = true
	}
	// 租约内先提交派发记录，后发出站请求。恢复时 armed 只允许观测。
	sendErr := send(ctx)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountingTimeout)
	defer cancel()
	if readErr := s.blockedSiteOperationRead(w); readErr != nil {
		if errors.Is(readErr, mq.ErrLeaseLost) {
			return false, readErr
		}
		s.readBudget.blocked = nil
		return false, s.recordNodeDrainBlocked(cleanup, task, armed, step)
	}
	if errors.Is(sendErr, errOperationWriteDenied) || errors.Is(sendErr, provider.ErrPodEvictionStorageUnverified) {
		return false, s.recordNodeDrainBlocked(cleanup, task, armed, step)
	}
	return s.recordNodeDrainDispatch(cleanup, task, armed, step, sendErr)
}

func (s Store) observeNodeDrainStep(ctx context.Context, task mq.Task, w work, plan nodeDrainRecord, step NodeDrainStep, client provider.PodEvictor, wait bool) (bool, error) {
	state, err := client.ObservePodEviction(ctx, step.target(plan.NodeDrainTarget))
	if err != nil {
		return s.retryNodeDrainRead(ctx, task, w, err)
	}
	if state == provider.EvictionPodAbsent {
		return false, s.recordNodeDrainAbsence(ctx, task, w, step)
	}
	if !wait || task.Attempts >= task.MaxAttempts {
		return false, s.stopNodeDrain(ctx, task, w, "node_drain_pod_still_present")
	}
	return true, nil
}

func (s Store) confirmNodeDrain(ctx context.Context, task mq.Task, w work, plan nodeDrainRecord, client provider.PodEvictor) (bool, error) {
	live, err := client.PreviewNodeDrain(ctx, plan.NodeDrainTarget)
	if err != nil {
		return s.retryNodeDrainRead(ctx, task, w, err)
	}
	morePods := !plan.verified || !live.Cordoned || live.OutsideScope != 0
	for _, pod := range live.Pods {
		morePods = morePods || pod.Disposition != provider.DrainSkipped
	}
	if morePods {
		return false, s.stopNodeDrain(ctx, task, w, "node_drain_node_still_occupied")
	}
	err = s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: NodeDrainObserved}, func(ctx context.Context, tx *sql.Tx) error {
		if err := checkNodeDrain(ctx, tx, &w); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", NodeDrainObserved, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return false, s.endUnavailable(ctx, task, w)
	}
	return false, err
}

func (s Store) retryNodeDrainRead(ctx context.Context, task mq.Task, w work, err error) (bool, error) {
	if readErr := s.blockedSiteOperationRead(w); readErr != nil {
		return false, readErr
	}
	if task.Attempts < task.MaxAttempts && remotePreflightRetryable(err) {
		return true, nil
	}
	return false, s.stopNodeDrain(ctx, task, w, "node_drain_read_unavailable")
}

func (s Store) stopNodeDrain(ctx context.Context, task mq.Task, w work, reason string) error {
	status := "needs_review"
	if w.Status == "queued" {
		status = "failed"
	}
	return s.transition(ctx, task, w.Status, status, reason, "")
}
