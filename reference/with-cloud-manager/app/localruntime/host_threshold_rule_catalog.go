package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
)

const hostThresholdSourceLimit = 40

type hostThresholdSource struct {
	Connector          string    `json:"connector"`
	Resource           string    `json:"resource"`
	LastSeenAt         time.Time `json:"last_seen_at"`
	Configured         int       `json:"configured"`
	Enabled            int       `json:"enabled"`
	DetailConfigured   int       `json:"detail_configured"`
	DetailEnabled      int       `json:"detail_enabled"`
	PressureConfigured int       `json:"pressure_configured"`
	PressureEnabled    int       `json:"pressure_enabled"`
}

type hostThresholdSources struct {
	Items []hostThresholdSource `json:"items"`
	Next  string                `json:"next,omitempty"`
}

func (s Store) hostThresholdSources(ctx context.Context, token string, scope identity.Scope, after string) (hostThresholdSources, error) {
	result := hostThresholdSources{Items: []hostThresholdSource{}}
	if after != "" && !validLabel.MatchString(after) {
		return result, ErrInvalid
	}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) (retErr error) {
		if _, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `WITH sources AS (
			SELECT c.connector_id,h.resource_id,h.measured_at
			FROM cmp_local_connectors c CROSS JOIN LATERAL (
				SELECT resource_id,measured_at FROM cmp_local_host_samples h
				WHERE (h.tenant_id,h.project_id,h.connector_id)=(c.tenant_id,c.project_id,c.connector_id)
				ORDER BY minute DESC LIMIT 1
			) h
			WHERE (c.tenant_id,c.project_id)=($1,$2) AND c.revoked_at IS NULL AND c.connector_id>$3
			ORDER BY c.connector_id LIMIT $4
		)
		SELECT h.connector_id,h.resource_id,h.measured_at,basic.configured,basic.enabled,detail.configured,detail.enabled,
			pressure.configured,pressure.enabled
		FROM sources h
		CROSS JOIN LATERAL (
			SELECT count(*) AS configured,count(*) FILTER (WHERE enabled) AS enabled FROM cmp_local_host_threshold_rules r
			WHERE (r.tenant_id,r.project_id,r.connector_id,r.resource_id)=($1,$2,h.connector_id,h.resource_id)
		) basic
		CROSS JOIN LATERAL (
			SELECT count(*) AS configured,count(*) FILTER (WHERE enabled) AS enabled FROM cmp_local_host_detail_threshold_rules r
			WHERE (r.tenant_id,r.project_id,r.connector_id,r.resource_id)=($1,$2,h.connector_id,h.resource_id)
		) detail
		CROSS JOIN LATERAL (
			SELECT count(*) AS configured,count(*) FILTER (WHERE enabled) AS enabled FROM cmp_local_host_pressure_threshold_rules r
			WHERE (r.tenant_id,r.project_id,r.connector_id,r.resource_id)=($1,$2,h.connector_id,h.resource_id)
		) pressure
		ORDER BY h.connector_id`,
			scope.Tenant, scope.Project, after, hostThresholdSourceLimit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var item hostThresholdSource
			if err := rows.Scan(&item.Connector, &item.Resource, &item.LastSeenAt, &item.Configured, &item.Enabled,
				&item.DetailConfigured, &item.DetailEnabled, &item.PressureConfigured, &item.PressureEnabled); err != nil {
				return err
			}
			result.Items = append(result.Items, item)
		}
		return rows.Err()
	})
	if err == nil && len(result.Items) > hostThresholdSourceLimit {
		result.Items = result.Items[:hostThresholdSourceLimit]
		result.Next = result.Items[hostThresholdSourceLimit-1].Connector
	}
	return result, err
}
