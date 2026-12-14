package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"with-cloud-manager/internal/identity"
)

const websiteRuleSourceLimit = 40

type websiteRuleSource struct {
	Connector  string    `json:"connector"`
	Site       string    `json:"site"`
	Format     string    `json:"format"`
	LastSeenAt time.Time `json:"last_seen_at"`
	Configured int       `json:"configured"`
	Enabled    int       `json:"enabled"`
}

type websiteRuleSources struct {
	Items []websiteRuleSource `json:"items"`
	Next  string              `json:"next,omitempty"`
}

func (s Store) websiteRuleSources(ctx context.Context, token string, scope identity.Scope, connector, after string) (websiteRuleSources, error) {
	result := websiteRuleSources{Items: []websiteRuleSource{}}
	first, site, _ := strings.Cut(after, "/")
	if connector != "" && !validLabel.MatchString(connector) ||
		after != "" && (!validLabel.MatchString(first) || !validLabel.MatchString(site) || connector != "" && connector != first) {
		return result, ErrInvalid
	}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) (retErr error) {
		if _, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage); err != nil {
			return err
		}
		query := `WITH sources AS (
			SELECT s.connector_id,s.site_id,s.format,s.last_seen_at
			FROM cmp_local_website_traffic_sources s JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
			WHERE (s.tenant_id,s.project_id)=($1,$2) AND c.revoked_at IS NULL
			  AND (s.connector_id,s.site_id)>($3,$4)`
		args := []any{scope.Tenant, scope.Project, first, site, websiteRuleSourceLimit + 1}
		if connector != "" {
			query += " AND s.connector_id=$6"
			args = append(args, connector)
		}
		rows, err := tx.QueryContext(ctx, query+` ORDER BY s.connector_id,s.site_id LIMIT $5
		)
		SELECT s.connector_id,s.site_id,s.format,s.last_seen_at,count(r.metric),count(r.metric) FILTER (WHERE r.enabled)
		FROM sources s LEFT JOIN cmp_local_website_traffic_rules r
		  ON (r.tenant_id,r.project_id,r.connector_id,r.site_id)=($1,$2,s.connector_id,s.site_id)
		GROUP BY s.connector_id,s.site_id,s.format,s.last_seen_at
		ORDER BY s.connector_id,s.site_id`, args...)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var item websiteRuleSource
			if err := rows.Scan(&item.Connector, &item.Site, &item.Format, &item.LastSeenAt, &item.Configured, &item.Enabled); err != nil {
				return err
			}
			result.Items = append(result.Items, item)
		}
		return rows.Err()
	})
	if err == nil && len(result.Items) > websiteRuleSourceLimit {
		result.Items = result.Items[:websiteRuleSourceLimit]
		last := result.Items[websiteRuleSourceLimit-1]
		result.Next = last.Connector + "/" + last.Site
	}
	return result, err
}
