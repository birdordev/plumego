package inventory

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type ClusterWorkloadStatus struct {
	AsOf           time.Time                      `json:"as_of"`
	State          string                         `json:"state"`
	ClusterVersion *ClusterVersionObservation     `json:"cluster_version,omitempty"`
	Snapshot       *ClusterWorkloadStatusSnapshot `json:"snapshot,omitempty"`
	Watch          *ClusterWorkloadStatusPlan     `json:"watch,omitempty"`
}

type ClusterVersionObservation struct {
	Version    string    `json:"version"`
	ObservedAt time.Time `json:"observed_at"`
}

type ClusterWorkloadStatusSnapshot struct {
	ID                  string     `json:"id"`
	Total               int        `json:"total"`
	ObservedAt          time.Time  `json:"observed_at"`
	WatchRoundStartedAt *time.Time `json:"watch_round_started_at,omitempty"`
}

type ClusterWorkloadStatusPlan struct {
	ScheduleID             string     `json:"schedule_id"`
	Provider               string     `json:"provider"`
	Enabled                bool       `json:"enabled"`
	Failures               int        `json:"failures"`
	FreshnessWindowSeconds int        `json:"freshness_window_seconds"`
	LastOutcome            string     `json:"last_outcome,omitempty"`
	LastFinishedAt         *time.Time `json:"last_finished_at,omitempty"`
}

// ReadClusterWorkloadStatus returns the visible collection and the watch state since the plan was last enabled.
func (s Store) ReadClusterWorkloadStatus(ctx context.Context, token string, q ClusterSnapshotQuery) (ClusterWorkloadStatus, error) {
	if !validClusterScope(q.Tenant, q.Account, q.Region, q.ID) || !validConfigurationQueryValue(q.Project, 256) {
		return ClusterWorkloadStatus{}, ErrInvalidQuery
	}
	var report ClusterWorkloadStatus
	err := s.readProject(ctx, token, Query{Tenant: q.Tenant, Project: q.Project}, func(tx *sql.Tx) error {
		var snapshot ClusterWorkloadStatusSnapshot
		var plan ClusterWorkloadStatusPlan
		var version ClusterVersionObservation
		var snapshotObserved *time.Time
		var enabled *bool
		err := tx.QueryRowContext(ctx, `SELECT transaction_timestamp(),COALESCE(o.kubernetes_cluster->>'version',''),o.observed_at,
			COALESCE(w.snapshot_id::text,''),
			COALESCE(jsonb_array_length(w.workloads),0),w.observed_at,
			CASE WHEN w.watch_snapshot_id=w.snapshot_id AND w.refresh_started_at>=watch.scheduled_at
				THEN w.refresh_started_at END,
			COALESCE(watch.schedule_id::text,''),a.provider,watch.enabled,
			CASE WHEN feedback.current AND watch.last_outcome IN ('failure','throttled') THEN watch.failures ELSE 0 END,
			GREATEST(3*watch.interval_seconds,$6),
			CASE WHEN feedback.current THEN COALESCE(watch.last_outcome,'') ELSE '' END,
			CASE WHEN feedback.current THEN watch.last_finished_at END
			FROM cmp_inventory_scopes AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
			JOIN cmp_inventory_objects AS o USING (scope_id)
			LEFT JOIN cmp_cluster_workloads AS w ON (w.scope_id,w.external_id)=(s.scope_id,o.external_id)
				AND w.credential_revision=a.credential_revision
			LEFT JOIN cmp_inventory_schedules AS watch
				ON (watch.tenant_id,watch.account_id,watch.region,watch.target_id)=(s.tenant_id,s.account_id,s.region,o.external_id)
				AND watch.kind='kubernetes-workload-watch'
			LEFT JOIN LATERAL (SELECT watch.last_finished_at>=watch.scheduled_at AND CASE
				WHEN watch.last_outcome='success' THEN watch.last_verified_success_revision=a.credential_revision
					AND watch.last_verified_success_at=watch.last_finished_at
				WHEN watch.last_outcome IN ('failure','throttled') THEN watch.last_verified_failure_revision=a.credential_revision
					AND watch.last_verified_failure_at=watch.last_finished_at
				ELSE false END AS current) AS feedback ON true`+directInventoryOwnershipJoins+
			` WHERE s.tenant_id=$1 AND (s.account_id,s.region,o.external_id)=($3,$4,$5)
			  AND `+currentCluster+" AND "+directAssetVisibility,
			q.Tenant, q.Project, q.Account, q.Region, q.ID, DefaultFreshnessWindow).
			Scan(&report.AsOf, &version.Version, &version.ObservedAt, &snapshot.ID, &snapshot.Total, &snapshotObserved, &snapshot.WatchRoundStartedAt,
				&plan.ScheduleID, &plan.Provider, &enabled, &plan.Failures, &plan.FreshnessWindowSeconds, &plan.LastOutcome, &plan.LastFinishedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrClusterWorkloadsNotFound
		}
		if err != nil {
			return err
		}
		if version.Version != "" {
			version.ObservedAt = version.ObservedAt.UTC()
			report.ClusterVersion = &version
		}
		if snapshotObserved != nil {
			snapshot.ObservedAt = *snapshotObserved
			report.Snapshot = &snapshot
		}
		if enabled != nil {
			plan.Enabled = *enabled
			report.Watch = &plan
		}
		report.State = clusterWorkloadState(report.AsOf, snapshot.WatchRoundStartedAt, report.Watch)
		return nil
	})
	if err != nil {
		return ClusterWorkloadStatus{}, err
	}
	return report, nil
}

func clusterWorkloadState(now time.Time, started *time.Time, watch *ClusterWorkloadStatusPlan) string {
	switch {
	case watch == nil:
		return "not_configured"
	case !watch.Enabled:
		return "paused"
	case started != nil && !now.Before(started.Add(time.Duration(watch.FreshnessWindowSeconds)*time.Second)):
		return "stale"
	case (watch.LastOutcome == "failure" || watch.LastOutcome == "throttled") &&
		(started == nil || (watch.LastFinishedAt != nil && !watch.LastFinishedAt.Before(*started))):
		return "retrying"
	case started == nil:
		return "pending"
	default:
		return "observing"
	}
}
