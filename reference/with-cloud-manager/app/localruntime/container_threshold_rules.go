package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const ContainerThresholdMigration = "0454_container_group_threshold_alerts"
const containerThresholdTable = "cmp_container_threshold_rules"
const maxContainerThresholdGroups = maxMonitoredContainers + 2
const containerThresholdFields = "group_key,enabled,minimum_containers,duration_minutes,revision,updated_at"
const containerThresholdRule = "container_group_threshold"

type ContainerThresholdRule struct {
	Group             string    `json:"group"`
	Enabled           bool      `json:"enabled"`
	MinimumContainers int       `json:"minimum_containers"`
	DurationMinutes   int       `json:"duration_minutes"`
	Revision          int64     `json:"revision,string"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type containerThresholdInput struct {
	Enabled           *bool `json:"enabled"`
	MinimumContainers int   `json:"minimum_containers"`
	DurationMinutes   int   `json:"duration_minutes"`
}

type containerThresholdPage struct {
	Items    []ContainerThresholdRule `json:"items"`
	Projects []string                 `json:"projects"`
}

func validContainerThresholdGroup(group string) bool {
	return group == "_all" || group == "_standalone" || validLabel.MatchString(group)
}

func (i containerThresholdInput) valid() bool {
	return i.Enabled != nil && i.MinimumContainers >= 1 && i.MinimumContainers <= maxMonitoredContainers &&
		i.DurationMinutes >= 1 && i.DurationMinutes <= 60
}

func scanContainerThreshold(row interface{ Scan(...any) error }) (ContainerThresholdRule, error) {
	var rule ContainerThresholdRule
	err := row.Scan(&rule.Group, &rule.Enabled, &rule.MinimumContainers, &rule.DurationMinutes, &rule.Revision, &rule.UpdatedAt)
	return rule, err
}

func (s Store) containerThresholds(ctx context.Context, token string, key containerScope) (containerThresholdPage, error) {
	result := containerThresholdPage{Items: []ContainerThresholdRule{}, Projects: []string{}}
	err := s.read(ctx, token, key.Scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		_, containers, err := readContainerSnapshot(ctx, tx, key)
		if err != nil {
			return err
		}
		for _, item := range containers {
			if item.Project != "" {
				result.Projects = append(result.Projects, item.Project)
			}
		}
		slices.Sort(result.Projects)
		result.Projects = slices.Compact(result.Projects)
		rows, err := tx.QueryContext(ctx, `SELECT `+containerThresholdFields+` FROM `+containerThresholdTable+` s
			WHERE `+containerKey+` ORDER BY group_key`, key.args()...)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			rule, err := scanContainerThreshold(rows)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, rule)
		}
		return rows.Err()
	})
	return result, err
}

func lockContainerThresholdSource(ctx context.Context, tx *sql.Tx, token string, key containerScope) (identity.Scope, error) {
	actor, err := identity.LockProjectAdmin(ctx, tx, token, key.Scope)
	if err != nil {
		return actor, err
	}
	var revoked bool
	err = tx.QueryRowContext(ctx, `SELECT revoked_at IS NOT NULL FROM cmp_local_connectors`+operationScope+` FOR UPDATE`,
		key.Tenant, key.Project, key.connector).Scan(&revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return actor, ErrMissing
	}
	if err != nil {
		return actor, err
	}
	if revoked {
		return actor, ErrConflict
	}
	var engine string
	err = tx.QueryRowContext(ctx, `SELECT s.engine FROM cmp_container_monitor_sources s WHERE `+containerKey+` FOR UPDATE`,
		key.args()...).Scan(&engine)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrMissing
	}
	return actor, err
}

func auditContainerThreshold(ctx context.Context, tx *sql.Tx, actor identity.Scope, key containerScope, group, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
		VALUES ($1,$2,'alert',$3,$4,'container-engine','',$5,'accepted',clock_timestamp())`,
		actor.Tenant, actor.Project, action, key.connector+"/"+key.engine+"/"+group, actor.Principal)
	return err
}

func MigrateContainerThresholds(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, ContainerThresholdMigration)
}

func EvaluateContainerThresholdAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.ContainerGroupThresholdAlerts(), tenant, project)
	return err
}
