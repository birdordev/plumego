package operations

import (
	"context"
	"database/sql"
	"regexp"

	"with-cloud-manager/internal/identity"
)

var dispatchRevisionPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

type WorkerRevisionEvidence struct {
	Revision      string `json:"revision"`
	Matched       int64  `json:"matched"`
	NotDispatched int64  `json:"not_dispatched"`
	Unverified    int64  `json:"unverified"`
}

const latencyWorkerRevisionSQL = `WITH cohort AS MATERIALIZED (
	SELECT o.operation_id,o.status,o.provider_request_id` + latencyCohortScopeSQL + latencyFullScopeSQL + latencyCohortLimitSQL + `
), classifications AS (
	SELECT CASE
		WHEN d.total=0 AND o.status='failed' AND COALESCE(o.provider_request_id,'')='' AND l.replayed_at IS NULL
			THEN 'not_dispatched'
		WHEN d.total=1 AND d.matching=1 AND
			(l.replayed_at IS NULL OR (a.provider='aws-ec2' AND $7='create' AND l.replay_worker_revision=$9))
			THEN 'matched'
		ELSE 'unverified' END AS result
	FROM cohort AS o
	JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id)=($1,$5)
	LEFT JOIN cmp_instance_launches AS l USING (operation_id)
	CROSS JOIN LATERAL (
		SELECT count(*) AS total,count(*) FILTER (WHERE e.dispatch_worker_revision=$9) AS matching
		FROM (SELECT dispatch_worker_revision FROM cmp_instance_operation_events
			WHERE operation_id=o.operation_id AND status='applying' LIMIT 2) AS e
	) AS d
)
SELECT count(*) FILTER (WHERE result='matched'), count(*) FILTER (WHERE result='not_dispatched'),
	count(*) FILTER (WHERE result='unverified') FROM classifications`

func readWorkerRevisionEvidence(ctx context.Context, tx *sql.Tx, actor identity.Scope, filter LatencyFilter) (*WorkerRevisionEvidence, error) {
	evidence := WorkerRevisionEvidence{Revision: filter.WorkerRevision}
	err := tx.QueryRowContext(ctx, latencyWorkerRevisionSQL, actor.Tenant, actor.Project, filter.From, filter.Until,
		filter.Account, filter.Region, filter.Action, LatencyLimit+1, filter.WorkerRevision).
		Scan(&evidence.Matched, &evidence.NotDispatched, &evidence.Unverified)
	if err != nil {
		return nil, err
	}
	return &evidence, nil
}
