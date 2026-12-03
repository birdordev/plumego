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

const ReadBudgetMigration = "0179_operation_read_budgets"
const RedfishReadBudgetMigration = "0326_redfish_operation_read_budgets"
const KubernetesSiteOperationReadBudgetMigration = "0328_kubernetes_site_operation_read_budgets"

type ConnectBudgetedOperator func(context.Context, identity.CloudAccountBinding, func(context.Context, bool) error) (provider.InstanceOperator, error)

// WithReadBudgetConnector 为三家优先云和 Redfish 操作装配读取额度检查。
func (s Store) WithReadBudgetConnector(connect ConnectBudgetedOperator) Store {
	s.connectBudgeted = connect
	return s
}

type operationReadDeferred struct{ retryAt time.Time }

func (*operationReadDeferred) Error() string { return "operation read deferred" }

// operationReadBudget is created per claim. Connect, read, dispatch and commit share one flow.
type operationReadBudget struct {
	identityStarted bool
	readStarted     bool
	dispatchArmed   bool
	blocked         error
}

func (s Store) workerConnector(task mq.Task, connect ConnectOperator) operationConnector {
	return func(ctx context.Context, target operationTarget) (provider.InstanceOperator, error) {
		if s.readBudget == nil || s.connectBudgeted == nil || (!publicCloudProvider(target.binding.Provider) && target.binding.Provider != provider.Redfish) {
			return connect(ctx, target.binding)
		}
		return s.connectBudgeted(ctx, target.binding, func(ctx context.Context, identityCheck bool) error {
			return s.checkReadBudget(ctx, task, target, identityCheck)
		})
	}
}

func (s Store) checkReadBudget(ctx context.Context, task mq.Task, target operationTarget, identityCheck bool) error {
	g := s.readBudget
	if g.dispatchArmed && !checksReadBudgetAfterArming(target.binding.Provider) {
		return ctx.Err()
	}
	if g.blocked != nil {
		return g.blocked
	}
	apiClass, started := "observation", &g.readStarted
	switch {
	case identityCheck:
		apiClass, started = "identity", &g.identityStarted
	case target.preflight:
		apiClass = "preflight"
	}
	first := !*started
	*started = true
	for {
		retryAt, wait, err := s.reserveReadRequest(ctx, task, target, apiClass)
		if err != nil {
			g.blocked = err
			return err
		}
		if wait == 0 {
			g.blocked = ctx.Err()
			return g.blocked
		}
		deadline, bounded := ctx.Deadline()
		if first || !bounded || time.Until(deadline) <= wait {
			g.blocked = &operationReadDeferred{retryAt: retryAt}
			return g.blocked
		}
		select {
		case <-ctx.Done():
			g.blocked = &operationReadDeferred{retryAt: retryAt}
			return g.blocked
		case <-time.After(wait):
		}
	}
}

func (s Store) reserveReadRequest(ctx context.Context, task mq.Task, target operationTarget, apiClass string) (time.Time, time.Duration, error) {
	var active bool
	var retryAt sql.NullTime
	var waitMillis int64
	armedRead := s.readBudget != nil && s.readBudget.dispatchArmed && checksReadBudgetAfterArming(target.binding.Provider)
	err := s.db.QueryRowContext(ctx, `WITH authorized AS MATERIALIZED (
		SELECT t.lease_until FROM cmp_operation_tasks AS t
		JOIN cmp_instance_operations AS o ON (o.tenant_id,o.operation_id)=(t.tenant_id,t.id)
		JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id)=(o.tenant_id,$4)
		WHERE (t.id,t.tenant_id,t.lease_owner)=($1,$2,$3) AND t.status='leased' AND t.lease_until>clock_timestamp()
		  AND o.action=$6 AND (($12 AND (o.status='queued' OR ($13 AND o.status='applying')
		      OR ($7='kubernetes-site' AND $6='drain-node' AND o.status='observing')))
		      OR (NOT $12 AND o.status IN ('applying','observing')))
		  AND a.mode IN ('read_only','write_enabled') AND (a.provider,a.credential_ref,a.credential_revision,a.remote_identity)=($7,$8,$9,$10)
		  AND ((o.account_id,o.region)=($4,$5) OR EXISTS (
			SELECT 1 FROM cmp_image_copy_intents AS i WHERE (i.operation_id,i.tenant_id)=(o.operation_id,o.tenant_id)
			  AND (i.source_account,i.source_region)=($4,$5)
		  )) FOR SHARE OF t,a
	), matched AS MATERIALIZED (
		SELECT tenant_id,account_id,region,action,next_at FROM cmp_operation_read_budgets
		WHERE provider=$7 AND api_class=$11 AND tenant_id IN ('',$2) AND account_id IN ('',$4)
		  AND region IN ('*',$5) AND action IN ('',$6) AND EXISTS (SELECT 1 FROM authorized)
		ORDER BY tenant_id,account_id,region,action FOR UPDATE
	), decision AS MATERIALIZED (
		SELECT * FROM cmp_reserve_cloud_read($7,$2,$4,$10,$5,
			CASE WHEN $11='identity' THEN 'identity' ELSE 'control-read' END,
			(SELECT lease_until FROM authorized),(SELECT max(next_at) FROM matched))
	), consumed AS (
		UPDATE cmp_operation_read_budgets AS b
		SET next_at=d.checked_at+b.min_interval_ms*interval '1 millisecond'
		FROM matched AS m CROSS JOIN decision AS d
		WHERE (b.provider,b.api_class)=($7,$11)
		  AND (b.tenant_id,b.account_id,b.region,b.action)=(m.tenant_id,m.account_id,m.region,m.action)
		  AND d.lease_valid AND d.retry_at IS NULL
	)
	SELECT lease_valid,retry_at,coalesce(ceil(extract(epoch FROM retry_at-checked_at)*1000)::bigint,0)
	FROM decision`, task.ID, task.TenantID, task.LeaseOwner, target.account, target.region, target.action,
		target.binding.Provider, target.binding.CredentialRef, target.binding.Revision, target.binding.RemoteIdentity,
		apiClass, target.preflight, armedRead).Scan(&active, &retryAt, &waitMillis)
	if err == nil && !active {
		err = mq.ErrLeaseLost
	}
	return retryAt.Time, time.Duration(waitMillis) * time.Millisecond, err
}

func checksReadBudgetAfterArming(name string) bool {
	return name == provider.Redfish || name == provider.KubernetesSite
}

func (s Store) finishRedfishFinalReadDeferral(ctx context.Context, task mq.Task, w work, sendErr error) (bool, error) {
	var deferred *operationReadDeferred
	if w.binding.Provider != provider.Redfish || s.readBudget == nil || !s.readBudget.dispatchArmed ||
		!errors.As(sendErr, &deferred) || s.readBudget.blocked != deferred {
		return false, nil
	}
	// 最终读取被拦截时没有发送写请求。原租约只用于记录终态。
	s.readBudget.blocked = nil
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountingTimeout)
	defer cancel()
	const reason = "dispatch_unavailable"
	err := s.recordWorkerResult(cleanup, task, workerResult{status: "failed", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		return writeTransition(ctx, tx, w.ID, "applying", "failed", reason, "")
	})
	return true, err
}
