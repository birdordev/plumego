package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
)

const FirstLeaseMigration = "0150_operation_first_lease"
const LatencyLimit = 10_000

var ErrLatencyWindowTooLarge = errors.New("operation latency window contains too many operations")

type LatencyFilter struct {
	BacklogFilter
	From, Until            time.Time
	Action                 string
	OperationIDsHash       bool
	OperationTargetsHash   bool
	OperationResourcesHash bool
	WorkerRevision         string
}

func (f LatencyFilter) Valid() bool {
	fullCohort := f.OperationIDsHash && f.Account != "" && f.Region != "" && f.Action != ""
	return f.BacklogFilter.Valid() && (f.Action == "" || operationKey.MatchString(f.Action)) &&
		(fullCohort || !f.OperationTargetsHash && !f.OperationResourcesHash) &&
		(f.WorkerRevision == "" || fullCohort && dispatchRevisionPattern.MatchString(f.WorkerRevision)) &&
		!f.From.IsZero() && f.From.Before(f.Until) && f.Until.Sub(f.From) <= 31*24*time.Hour &&
		f.From.Nanosecond()%1000 == 0 && f.Until.Nanosecond()%1000 == 0
}

type LatencyDistribution struct {
	Samples int64  `json:"samples"`
	P50MS   *int64 `json:"p50_ms,omitempty"`
	P95MS   *int64 `json:"p95_ms,omitempty"`
	MaxMS   *int64 `json:"max_ms,omitempty"`
}

type LatencyTotals struct {
	Accepted    int64               `json:"accepted"`
	Enqueued    int64               `json:"enqueued"`
	Succeeded   int64               `json:"succeeded"`
	Failed      int64               `json:"failed"`
	NeedsReview int64               `json:"needs_review"`
	Pending     int64               `json:"pending"`
	QueueWait   LatencyDistribution `json:"enqueue_to_first_lease"`
	Convergence LatencyDistribution `json:"dispatch_to_observed_success"`
}

type ProviderLatency struct {
	Provider string `json:"provider"`
	LatencyTotals
}

type LatencyScope struct {
	Tenant  string `json:"tenant"`
	Project string `json:"project"`
	Account string `json:"account,omitempty"`
	Region  string `json:"region,omitempty"`
	Action  string `json:"action,omitempty"`
}

type LatencyReport struct {
	AsOf                     time.Time               `json:"as_of"`
	From                     time.Time               `json:"from"`
	Until                    time.Time               `json:"until"`
	Scope                    LatencyScope            `json:"scope"`
	Summary                  LatencyTotals           `json:"summary"`
	Providers                []ProviderLatency       `json:"providers"`
	OperationIDsSHA256       string                  `json:"operation_ids_sha256,omitempty"`
	OperationTargetsSHA256   string                  `json:"operation_targets_sha256,omitempty"`
	OperationResourcesSHA256 string                  `json:"operation_resources_sha256,omitempty"`
	WorkerRevisionEvidence   *WorkerRevisionEvidence `json:"worker_revision_evidence,omitempty"`
}

func (s Store) Latency(ctx context.Context, token string, scope identity.Scope, filter LatencyFilter) (LatencyReport, error) {
	if !filter.Valid() {
		return LatencyReport{}, ErrInvalidQuery
	}
	report := LatencyReport{From: filter.From.UTC(), Until: filter.Until.UTC(), Providers: []ProviderLatency{}}
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		report.Scope = LatencyScope{Tenant: actor.Tenant, Project: actor.Project, Account: filter.Account, Region: filter.Region, Action: filter.Action}
		if err := readLatency(ctx, tx, actor, filter, &report); err != nil || filter.WorkerRevision == "" {
			return err
		}
		report.WorkerRevisionEvidence, err = readWorkerRevisionEvidence(ctx, tx, actor, filter)
		return err
	})
	if err != nil {
		return LatencyReport{}, err
	}
	return report, nil
}

const latencyCohortScopeSQL = `
	FROM cmp_instance_operations AS o
	WHERE (o.tenant_id,o.project_id)=($1,$2) AND o.created_at >= $3 AND o.created_at < $4
`

const latencyCohortSQL = `WITH cohort AS MATERIALIZED (
	SELECT o.operation_id,o.account_id,o.status,o.outcome_reason,
		CASE WHEN $17::boolean OR $18::boolean THEN o.external_id END AS external_id,
		CASE WHEN $18::boolean THEN o.resource_kind END AS resource_kind,
		CASE WHEN $18::boolean THEN o.volume_id END AS volume_id` + latencyCohortScopeSQL

const latencyFullScopeSQL = "AND o.account_id=$5 AND o.region=$6 AND o.action=$7\n"

const latencyCohortLimitSQL = `	ORDER BY o.created_at DESC,o.operation_id DESC LIMIT $8
`

const latencyReportSQL = latencyCohortLimitSQL + `
), cohort_size AS (SELECT count(*) AS total FROM cohort), operation_hashes AS (
	SELECT encode(sha256(convert_to(COALESCE(string_agg(operation_id,E'\n' ORDER BY operation_id COLLATE "C"),''),'UTF8')),'hex') AS ids,
		encode(sha256(convert_to(COALESCE(string_agg(operation_id||':'||encode(convert_to(COALESCE(external_id,''),'UTF8'),'hex'),
			E'\n' ORDER BY operation_id COLLATE "C") FILTER (WHERE $17::boolean),''),'UTF8')),'hex') AS targets,
		encode(sha256(convert_to(COALESCE(string_agg(
			encode(convert_to(operation_id,'UTF8'),'hex')||':'||encode(convert_to(resource_kind,'UTF8'),'hex')||':'||
			encode(convert_to(COALESCE(external_id,''),'UTF8'),'hex')||':'||encode(convert_to(COALESCE(volume_id,''),'UTF8'),'hex'),
			E'\n' ORDER BY operation_id COLLATE "C") FILTER (WHERE $18::boolean),''),'UTF8')),'hex') AS resources
	FROM cohort WHERE $10::boolean AND (SELECT total FROM cohort_size)<$8
), timings AS (
	SELECT a.provider,o.status,t.id IS NOT NULL AS enqueued,
		CASE WHEN t.first_lease_at BETWEEN t.created_at AND statement_timestamp()
			THEN floor(extract(epoch FROM (t.first_lease_at-t.created_at))*1000)::bigint END AS queue_ms,
		CASE WHEN e.dispatched_at<=e.succeeded_at AND e.succeeded_at<=statement_timestamp()
			THEN floor(extract(epoch FROM (e.succeeded_at-e.dispatched_at))*1000)::bigint END AS convergence_ms
	FROM cohort AS o
	JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id)=($1,o.account_id)
	LEFT JOIN cmp_operation_tasks AS t ON (t.tenant_id,t.id)=($1,o.operation_id) AND t.topic IN ($9,$11,$12,$13,$14,$15,$16,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$36,$37,$38,$39,$40,$41,$42,$43,$44,$45,$46,$47,$48,$49,$50,$51,$52,$53,$54,$55)
	LEFT JOIN LATERAL (
		SELECT first.recorded_at AS dispatched_at,
			(SELECT recorded_at FROM cmp_instance_operation_events
				WHERE operation_id=o.operation_id AND status='succeeded' AND event_id>first.event_id
				ORDER BY event_id DESC LIMIT 1) AS succeeded_at
		FROM (SELECT event_id,recorded_at FROM cmp_instance_operation_events
			WHERE operation_id=o.operation_id AND status='applying' ORDER BY event_id LIMIT 1) AS first
		WHERE o.status='succeeded' AND o.outcome_reason IS DISTINCT FROM 'manual_review'
		AND NOT EXISTS (SELECT FROM cmp_instance_operation_events WHERE operation_id=o.operation_id AND status='needs_review')
	) AS e ON true
	WHERE (SELECT total FROM cohort_size)<$8
)
SELECT statement_timestamp(),(SELECT total FROM cohort_size),GROUPING(provider),COALESCE(provider,''),
	CASE WHEN $10 AND GROUPING(provider)=1 THEN (SELECT ids FROM operation_hashes) ELSE '' END,
	CASE WHEN $17 AND GROUPING(provider)=1 THEN (SELECT targets FROM operation_hashes) ELSE '' END,
	CASE WHEN $18 AND GROUPING(provider)=1 THEN (SELECT resources FROM operation_hashes) ELSE '' END,
	count(*),count(*) FILTER (WHERE enqueued),count(*) FILTER (WHERE status='succeeded'),
	count(*) FILTER (WHERE status='failed'),count(*) FILTER (WHERE status='needs_review'),
	count(*) FILTER (WHERE status NOT IN ('succeeded','failed','needs_review')),
	count(queue_ms),percentile_disc(0.5) WITHIN GROUP (ORDER BY queue_ms),
	percentile_disc(0.95) WITHIN GROUP (ORDER BY queue_ms),max(queue_ms),
	count(convergence_ms),percentile_disc(0.5) WITHIN GROUP (ORDER BY convergence_ms),
	percentile_disc(0.95) WITHIN GROUP (ORDER BY convergence_ms),max(convergence_ms)
FROM timings GROUP BY GROUPING SETS ((),(provider)) ORDER BY GROUPING(provider) DESC,provider`

func latencyQuery(filter LatencyFilter) string {
	if filter.Account != "" && filter.Region != "" && filter.Action != "" {
		// Let the shared prepared plan locate the composite index with the full scope.
		return latencyCohortSQL + latencyFullScopeSQL + latencyReportSQL
	}
	return latencyCohortSQL + "AND ($5='' OR o.account_id=$5) AND ($6='' OR o.region=$6) AND ($7='' OR o.action=$7)\n" + latencyReportSQL
}

func readLatency(ctx context.Context, tx *sql.Tx, actor identity.Scope, filter LatencyFilter, report *LatencyReport) (retErr error) {
	rows, err := tx.QueryContext(ctx, latencyQuery(filter), actor.Tenant, actor.Project, filter.From, filter.Until,
		filter.Account, filter.Region, filter.Action, LatencyLimit+1, topic, filter.OperationIDsHash, powerCorrectionTopic, deletionObservationTopic,
		volumeObservationTopic, alibabaDeletionObservationTopic, tencentRetirementObservationTopic, huaweiDeletionObservationTopic,
		filter.OperationTargetsHash, filter.OperationResourcesHash, alibabaClassicListenerRenameTopic, alibabaClassicTargetGroupRenameTopic, alibabaClassicBackendWeightTopic, alibabaClassicBackendDetachTopic, alibabaClassicBackendAttachTopic, dnsCNAMETopic, dnsMXTopic, dnsTXTTopic, cacheBackupTopic, tencentCacheBackupTopic, alibabaCacheBackupTopic, cacheRecoveryTopic, alibabaCacheRecoveryTopic, huaweiCacheRecoveryTopic, alibabaClassicCacheRecoveryTopic, huaweiClusterCacheRecoveryTopic, bucketPublicAccessBlockTopic, databaseBackupTopic, alibabaDatabaseBackupTopic, tencentDatabaseBackupTopic, rdsDatabaseBackupTopic, databaseRecoveryBackupTopic, huaweiDatabaseRecoveryTopic, tencentPostgresRecoveryTopic, alibabaPostgresRecoveryTopic, alibabaSQLServerRecoveryTopic, tencentSQLServerRecoveryTopic, tencentSQLServerPointRecoveryTopic, tencentSQLServerSelectedRecoveryTopic, tencentSQLServerFileRecoveryTopic, tencentSQLServerRegionalRecoveryTopic, tencentSQLServerRegionalPointRecoveryTopic, tencentSQLServerRegionalFileRecoveryTopic, workloadRestartTopic, nodeSchedulingTopic, nodeDrainTopic, cronJobSuspensionTopic)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		var group, total int
		var row ProviderLatency
		var ids, targets, resources string
		queue, converge := &row.QueueWait, &row.Convergence
		if err := rows.Scan(&report.AsOf, &total, &group, &row.Provider, &ids, &targets, &resources, &row.Accepted, &row.Enqueued, &row.Succeeded,
			&row.Failed, &row.NeedsReview, &row.Pending, &queue.Samples, &queue.P50MS, &queue.P95MS, &queue.MaxMS,
			&converge.Samples, &converge.P50MS, &converge.P95MS, &converge.MaxMS); err != nil {
			return err
		}
		if total > LatencyLimit {
			return ErrLatencyWindowTooLarge
		}
		if group == 1 {
			report.Summary = row.LatencyTotals
			report.OperationIDsSHA256 = ids
			report.OperationTargetsSHA256 = targets
			report.OperationResourcesSHA256 = resources
		} else {
			report.Providers = append(report.Providers, row)
		}
	}
	return rows.Err()
}
