package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/provider"
)

var errObservationDeferred = errors.New("observation deferred after Redfish acceptance")

func (s Store) dispatchBareMetalMutation(ctx context.Context, task mq.Task, w work, dispatch provider.BareMetalDispatch, err error, reason string) (bool, error) {
	var apply func(context.Context) (singleMutationReceipt, error)
	if dispatch != nil {
		apply = func(ctx context.Context) (singleMutationReceipt, error) {
			observeNotBefore, err := dispatch(ctx)
			return singleMutationReceipt{observeNotBefore: observeNotBefore}, err
		}
	}
	return s.dispatchSingleMutationReceipt(ctx, task, w, apply, err, reason)
}

func (s Store) recordRedfishAcceptance(ctx context.Context, task mq.Task, observeNotBefore time.Time) error {
	const reason = "provider_accepted"
	// 将受理事件与首次核验的排程一并提交，Worker 接管时直接进入只读核验。
	err := s.recordWorkerResult(ctx, task, workerResult{status: "observing", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		if err := writeTransition(ctx, tx, task.ID, "applying", "observing", reason, ""); err != nil {
			return err
		}
		// 用数据库时钟排程，消除 Worker 与数据库的时钟偏差。
		delay := max(time.Until(observeNotBefore), workerRetryDelay)
		var retryAt time.Time
		if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()+$1::bigint*interval '1 millisecond'`,
			delay.Round(time.Millisecond).Milliseconds()).Scan(&retryAt); err != nil {
			return err
		}
		return deferOperation(ctx, tx, task, retryAt)
	})
	if err != nil {
		return err
	}
	return errObservationDeferred
}
