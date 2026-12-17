package alerts

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

var ErrInvalid = errors.New("invalid alert query or identifier")
var ErrStale = errors.New("alert acknowledgement requires the current open revision")
var alertID = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)
var alertReference = regexp.MustCompile(`^[a-f0-9]{6}$`)

const DefaultLimit = 50

type Alert struct {
	ID                     string                  `json:"id"`
	Rule                   string                  `json:"rule"`
	SubjectID              string                  `json:"subject_id"`
	ResourceKind           string                  `json:"resource_kind"`
	AssetID                string                  `json:"asset_id,omitempty"`
	NodeUID                string                  `json:"node_uid,omitempty"`
	WorkloadUID            string                  `json:"workload_uid,omitempty"`
	Account                string                  `json:"account"`
	Region                 string                  `json:"region,omitempty"`
	SourceStatus           string                  `json:"source_status"`
	Status                 string                  `json:"status"`
	OpenedAt               time.Time               `json:"opened_at"`
	AcknowledgedAt         *time.Time              `json:"acknowledged_at,omitempty"`
	AcknowledgedBy         string                  `json:"acknowledged_by,omitempty"`
	ResolvedAt             *time.Time              `json:"resolved_at,omitempty"`
	ResolutionReason       string                  `json:"resolution_reason,omitempty"`
	SilencedUntil          *time.Time              `json:"silenced_until,omitempty"`
	Revision               int64                   `json:"revision"`
	BudgetScope            *BudgetScope            `json:"budget_scope,omitempty"`
	ServiceRestartEvidence *ServiceRestartEvidence `json:"service_restart_evidence,omitempty"`
}

type BudgetScope struct {
	Period   string `json:"period"`
	Source   string `json:"source"`
	Currency string `json:"currency"`
	Basis    string `json:"basis"`
	Center   string `json:"center,omitempty"`
}

type Query struct {
	Status    string
	Rule      string
	After     string
	Reference string
	Limit     int
}

type Page struct {
	Items []Alert `json:"items"`
	Next  string  `json:"next,omitempty"`
}

type Store struct {
	db       *sql.DB
	evaluate ProjectEvaluation
}

func NewStore(db *sql.DB) Store { return Store{db: db} }

func authorize(ctx context.Context, tx *sql.Tx, token string, scope identity.Scope, permission identity.Permission) (identity.Scope, bool, error) {
	store := identity.NewStore(tx)
	actor, err := store.AuthenticateRequest(ctx, token)
	if err != nil {
		return identity.Scope{}, false, err
	}
	if actor.Tenant != scope.Tenant {
		return identity.Scope{}, false, identity.ErrForbidden
	}
	actor.Project = scope.Project
	member, err := store.AuthorizeProject(ctx, actor, permission)
	return actor, member.Role == "admin", err
}

const alertFields = `alert_id::text,rule,subject_id,resource_kind,account_id,region,source_status,
	CASE WHEN resolved_at IS NOT NULL THEN 'resolved' WHEN acknowledged_at IS NOT NULL THEN 'acknowledged' ELSE 'open' END,
	opened_at,acknowledged_at,COALESCE(acknowledged_by,''),resolved_at,revision,
	COALESCE(asset_id,''),COALESCE(resolution_reason,''),notification_silenced_until`

func scanAlert(row interface{ Scan(...any) error }, a *Alert) error {
	err := row.Scan(&a.ID, &a.Rule, &a.SubjectID, &a.ResourceKind, &a.Account, &a.Region, &a.SourceStatus,
		&a.Status, &a.OpenedAt, &a.AcknowledgedAt, &a.AcknowledgedBy, &a.ResolvedAt, &a.Revision, &a.AssetID, &a.ResolutionReason, &a.SilencedUntil)
	if err == nil && (a.Rule == KubernetesNodeNotReadyRule || a.Rule == KubernetesNodeConditionRule) {
		subject := a.SubjectID
		if a.Rule == KubernetesNodeConditionRule {
			subject = strings.TrimSuffix(subject, "/"+a.SourceStatus)
		}
		a.NodeUID = subject[strings.LastIndexByte(subject, '/')+1:]
	}
	if err == nil && (a.Rule == KubernetesRolloutDeadlineRule || a.Rule == KubernetesJobFailedRule) {
		a.WorkloadUID = a.SubjectID[strings.LastIndexByte(a.SubjectID, '/')+1:]
	}
	return err
}

func alertStatusCondition(status string) (string, error) {
	switch status {
	case "", "active":
		return " AND resolved_at IS NULL", nil
	case "open":
		return " AND resolved_at IS NULL AND acknowledged_at IS NULL", nil
	case "acknowledged":
		return " AND resolved_at IS NULL AND acknowledged_at IS NOT NULL", nil
	case "resolved":
		return " AND resolved_at IS NOT NULL", nil
	case "all":
		return "", nil
	default:
		return "", ErrInvalid
	}
}

func validAlertRule(rule string) bool {
	switch rule {
	case "", "operation_review", "operation_delayed", "scan_failures", "scan_stale", "billing_budget_warning", "billing_budget_exceeded",
		"bucket_encryption_unconfigured", "bucket_versioning_inactive", "bucket_acl_public", "bucket_public_access_block_incomplete", "tag_noncompliant", "operation_queue_anomaly", "operation_queue_recovery",
		"bucket_replication_not_active", "bucket_lifecycle_expiration_configured", "bucket_retention_incomplete",
		"database_backup_coverage", "database_restore_coverage", "cache_backup_coverage", "instance_power_drift", "bare_metal_health",
		KubernetesNodeNotReadyRule, KubernetesNodeConditionRule, KubernetesRolloutDeadlineRule, KubernetesJobFailedRule, "kubernetes_pod_unhealthy", "kubernetes_pod_namespace_threshold", "docker_container_unhealthy", "containerd_container_unhealthy", "podman_container_unhealthy", "container_group_threshold", "website_traffic_threshold", "firewall_scan_detected", "firewall_scan_correlated", "website_tls_health", "linux_host_threshold", "linux_host_detail_threshold", "linux_host_pressure_threshold", "local_connector_offline", "linux_host_sampling_stale", "kubernetes_pod_source_stale", "container_source_unhealthy", "website_traffic_source_unhealthy", "local_protection_schedule_unhealthy", "local_repository_unhealthy", "local_mysql_binlog_archive_unhealthy", "local_postgres_wal_archive_unhealthy", "local_recovery_objectives_unhealthy", "local_recovery_overdue", "site_integrity_drift", "site_integrity_unverified", "site_malware_detected", "site_malware_unverified",
		BareMetalStorageHealthRule, BareMetalFanHealthRule, BareMetalPowerSupplyHealthRule, BareMetalTemperatureHealthRule, BareMetalMemoryHealthRule, BareMetalProcessorHealthRule:
		return true
	default:
		return false
	}
}

func visibleAlert(adminParameter string) string {
	return "(" + adminParameter + " OR rule NOT IN ('billing_budget_warning','billing_budget_exceeded'))"
}

func (s Store) List(ctx context.Context, token string, scope identity.Scope, q Query) (Page, error) {
	condition, err := alertStatusCondition(q.Status)
	if err != nil || !validAlertRule(q.Rule) || (q.After != "" && !alertID.MatchString(q.After)) ||
		(q.Reference != "" && !alertReference.MatchString(q.Reference)) || q.Limit < 1 || q.Limit > 100 {
		return Page{}, ErrInvalid
	}
	page := Page{Items: make([]Alert, 0)}
	err = dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) (resultErr error) {
		actor, admin, err := authorize(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		statement := "SELECT " + alertFields + " FROM cmp_project_alerts WHERE (tenant_id,project_id)=($1,$2)" + condition
		params := []any{actor.Tenant, actor.Project, q.Limit + 1, q.Rule, admin, q.Reference}
		statement += " AND ($4='' OR rule=$4) AND " + visibleAlert("$5") + " AND ($6='' OR right(alert_id::text,6)=$6)"
		if q.After != "" {
			var anchor time.Time
			err := tx.QueryRowContext(ctx, `SELECT opened_at FROM cmp_project_alerts
				WHERE (tenant_id,project_id,alert_id)=($1,$2,$3::uuid) AND `+visibleAlert("$4")+
				` AND ($5='' OR right(alert_id::text,6)=$5)`, actor.Tenant, actor.Project, q.After, admin, q.Reference).Scan(&anchor)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrInvalid
			}
			if err != nil {
				return err
			}
			statement += " AND (opened_at,alert_id)<($7,$8::uuid)"
			params = append(params, anchor, q.After)
		}
		rows, err := tx.QueryContext(ctx, statement+" ORDER BY opened_at DESC,alert_id DESC LIMIT $3", params...)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
		for rows.Next() {
			if len(page.Items) == q.Limit {
				page.Next = page.Items[q.Limit-1].ID
				break
			}
			var item Alert
			if err := scanAlert(rows, &item); err != nil {
				return err
			}
			page.Items = append(page.Items, item)
		}
		return rows.Err()
	})
	if err != nil {
		return Page{}, err
	}
	return page, nil
}

func (s Store) Get(ctx context.Context, token string, scope identity.Scope, id string) (Alert, error) {
	if !alertID.MatchString(id) {
		return Alert{}, ErrInvalid
	}
	var alert Alert
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		actor, admin, err := authorize(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		err = scanAlert(tx.QueryRowContext(ctx, "SELECT "+alertFields+` FROM cmp_project_alerts
			WHERE (tenant_id,project_id,alert_id)=($1,$2,$3::uuid) AND `+visibleAlert("$4"), actor.Tenant, actor.Project, id, admin), &alert)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		return readAlertDetail(ctx, tx, actor, &alert)
	})
	if err != nil {
		return Alert{}, err
	}
	return alert, nil
}

func (s Store) Acknowledge(ctx context.Context, token string, scope identity.Scope, id string, revision int64) (Alert, error) {
	if !alertID.MatchString(id) || revision < 1 {
		return Alert{}, ErrInvalid
	}
	var alert Alert
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, _, err := authorize(ctx, tx, token, scope, identity.Manage)
		if err != nil {
			return err
		}
		err = scanAlert(tx.QueryRowContext(ctx, `UPDATE cmp_project_alerts
			SET acknowledged_at=GREATEST(clock_timestamp(),opened_at),acknowledged_by=$5,revision=revision+1
			WHERE (tenant_id,project_id,alert_id,revision)=($1,$2,$3::uuid,$4)
			  AND acknowledged_at IS NULL AND resolved_at IS NULL RETURNING `+alertFields,
			actor.Tenant, actor.Project, id, revision, actor.Principal), &alert)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		return readAlertDetail(ctx, tx, actor, &alert)
	})
	if err != nil {
		return Alert{}, err
	}
	return alert, nil
}

func readBudgetScope(ctx context.Context, tx *sql.Tx, actor identity.Scope, alert *Alert) error {
	if alert.Rule != "billing_budget_warning" && alert.Rule != "billing_budget_exceeded" {
		return nil
	}
	var scope BudgetScope
	table, center := "cmp_billing_budgets", "''"
	if alert.ResourceKind == "billing-cost-center-budget" {
		table, center = "cmp_billing_cost_center_budgets", "center"
	}
	err := tx.QueryRowContext(ctx, `SELECT to_char(period,'YYYY-MM'),source,currency,basis,`+center+` FROM `+table+`
		WHERE (tenant_id,project_id,budget_id)=($1,$2,$3::uuid)`, actor.Tenant, actor.Project, alert.SubjectID).
		Scan(&scope.Period, &scope.Source, &scope.Currency, &scope.Basis, &scope.Center)
	if err == nil {
		alert.BudgetScope = &scope
	}
	return err
}
