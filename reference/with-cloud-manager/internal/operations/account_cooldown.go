package operations

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const AccountCooldownMigration = "0174_operation_account_cooldown"

type accountThrottle struct {
	revision int64
	delay    time.Duration
}

type operationTarget struct {
	account, region, action string
	binding                 identity.CloudAccountBinding
	preflight               bool
}

type operationConnector func(context.Context, operationTarget) (provider.InstanceOperator, error)

type throttleObserver interface {
	WithThrottleObserver(func(time.Duration)) provider.InstanceOperator
}

type operationThrottles map[string]accountThrottle

func (t *operationThrottles) connector(connect operationConnector) operationConnector {
	return func(ctx context.Context, target operationTarget) (provider.InstanceOperator, error) {
		client, err := connect(ctx, target)
		account, binding := target.account, target.binding
		if !publicCloudProvider(binding.Provider) {
			return client, err
		}
		observe := func(delay time.Duration) {
			delay = min(max(delay, 15*time.Second), 24*time.Hour)
			if *t == nil {
				*t = make(operationThrottles)
			}
			if (*t)[account].delay < delay {
				(*t)[account] = accountThrottle{revision: binding.Revision, delay: delay}
			}
		}
		var failure *provider.Failure
		if errors.As(err, &failure) && failure.Kind == provider.Throttled {
			observe(failure.RetryAfter)
		}
		if client, ok := client.(throttleObserver); ok && err == nil {
			return client.WithThrottleObserver(observe), nil
		}
		return client, err
	}
}

func (s Store) recordAccountCooldowns(ctx context.Context, task mq.Task, throttles operationThrottles) error {
	return s.withLease(ctx, task, func(tx *sql.Tx) error {
		// An image copy between two different accounts may produce two records. Lock the
		// account rows in a consistent order.
		for _, account := range slices.Sorted(maps.Keys(throttles)) {
			throttle := throttles[account]
			_, err := tx.ExecContext(ctx, `INSERT INTO cmp_operation_account_cooldowns (tenant_id,account_id,retry_at)
				SELECT tenant_id,account_id,statement_timestamp()+$4::bigint*interval '1 millisecond'
				FROM cmp_cloud_accounts WHERE (tenant_id,account_id,credential_revision)=($1,$2,$3)
				FOR SHARE
				ON CONFLICT (tenant_id,account_id) DO UPDATE SET retry_at=GREATEST(cmp_operation_account_cooldowns.retry_at,EXCLUDED.retry_at)
				WHERE cmp_operation_account_cooldowns.retry_at<EXCLUDED.retry_at`,
				task.TenantID, account, throttle.revision, throttle.delay.Milliseconds())
			if err != nil {
				return err
			}
		}
		return nil
	})
}
