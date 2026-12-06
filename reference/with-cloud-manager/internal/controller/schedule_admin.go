package controller

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

// 旧版控制器只写完成时间。核对时间可避免把上一次的失败原因关联到它结算的新结果。
const scheduleFailureField = `CASE WHEN last_outcome IN ('failure','throttled') AND last_failure_at=last_finished_at
	THEN COALESCE(last_failure_reason,'') ELSE '' END`
const scheduleFields = "schedule_id::text,region,kind,target_id,interval_seconds,enabled,alert_on_finding,config_revision,next_at,failures,COALESCE(last_outcome,''),last_finished_at,bucket_batch_rejected," + scheduleFailureField + "," + verifiedFailureRevision
const manageableSchedule = `(target_id='' OR kind IN ('database-backups','database-restore-windows','cache-backups',
	'kubernetes-nodes','kubernetes-claims','kubernetes-services','kubernetes-ingresses','kubernetes-namespace-policies','kubernetes-workload-policies','kubernetes-network-policies','kubernetes-storage-classes','kubernetes-volume-snapshots','kubernetes-node-pools','kubernetes-workloads','kubernetes-workload-watch','` + IdleScheduleKind + `'))`

var regionIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
var scheduleTargetID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

type Schedule struct {
	ID                  string        `json:"id"`
	Region              string        `json:"region"`
	Kind                provider.Kind `json:"kind"`
	TargetID            string        `json:"target_id,omitempty"`
	Interval            int           `json:"interval_seconds"`
	Enabled             bool          `json:"enabled"`
	AlertOnFinding      bool          `json:"alert_on_finding"`
	Revision            int64         `json:"revision"`
	NextAt              time.Time     `json:"next_at"`
	Failures            int           `json:"failures"`
	LastOutcome         string        `json:"last_outcome,omitempty"`
	LastFailureReason   string        `json:"last_failure_reason,omitempty"`
	LastFinished        *time.Time    `json:"last_finished_at,omitempty"`
	BucketBatchRejected *int          `json:"bucket_batch_rejected,omitempty"`
}

type ScheduleSettings struct {
	Interval       int   `json:"interval_seconds"`
	Enabled        *bool `json:"enabled"`
	AlertOnFinding *bool `json:"alert_on_finding,omitempty"`
}

type RegisterSchedule struct {
	Region   string        `json:"region"`
	Kind     provider.Kind `json:"kind"`
	TargetID string        `json:"target_id,omitempty"`
	ScheduleSettings
}

type ChangeSchedule struct {
	ScheduleSettings
	RunNow bool `json:"run_now,omitempty"`
}

func (s ScheduleSettings) valid() bool {
	return s.Interval >= 60 && s.Interval <= 604800 && s.Enabled != nil
}

func (s RegisterSchedule) valid() bool {
	if !s.ScheduleSettings.valid() {
		return false
	}
	if s.AlertOnFinding != nil && *s.AlertOnFinding && !supportsScheduleFindingAlert(s.Kind) {
		return false
	}
	if s.Kind == IdleScheduleKind && !validIdleScheduleInterval(s.Interval) {
		return false
	}
	if s.Kind == IdleScheduleKind || s.Kind == CacheBackupScheduleKind || isDatabaseObservationSchedule(s.Kind) || isClusterObservationSchedule(s.Kind) {
		return regionIdentifier.MatchString(s.Region) && s.Region != "global" && scheduleTargetID.MatchString(s.TargetID)
	}
	if s.TargetID != "" {
		return false
	}
	if isBucketSettingSchedule(string(s.Kind)) {
		return s.Region == provider.ObjectBucketGlobalScope
	}
	return validDiscoverySchedule(s.Region, s.Kind)
}

func validDiscoverySchedule(region string, kind provider.Kind) bool {
	if !kind.Valid() {
		return false
	}
	switch kind {
	case provider.Region:
		return region == ""
	case provider.DNSZone:
		return region == provider.DNSGlobalScope
	case provider.ObjectBucket:
		return region == provider.ObjectBucketGlobalScope
	default:
		return regionIdentifier.MatchString(region) && region != "global"
	}
}

func ParseScheduleID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		return 0, identity.ErrAccountInvalid
	}
	return id, nil
}

func (s Store) scheduleAccount(ctx context.Context, token string, scope identity.Scope, account string, write bool,
	work func(*sql.Tx, identity.Scope, scheduleAccountBinding) error) error {
	options := sql.TxOptions{ReadOnly: !write}
	if !write {
		options.Isolation = sql.LevelRepeatableRead
	}
	return dbutil.WithTransaction(ctx, s.db, &options, func(tx *sql.Tx) error {
		auth := identity.NewStore(tx)
		actor, err := auth.AuthenticateRequest(ctx, token)
		if err != nil {
			return err
		}
		if actor.Tenant != scope.Tenant {
			return identity.ErrForbidden
		}
		actor.Project = scope.Project
		if _, err := auth.AuthorizeProject(ctx, actor, identity.Manage); err != nil {
			return err
		}
		binding, err := readScheduleAccount(ctx, tx, actor, account, write)
		if err != nil {
			return err
		}
		return work(tx, actor, binding)
	})
}

type scheduleAccountBinding struct {
	provider, remoteIdentity, mode string
	credentialRevision             int64
}

func (b scheduleAccountBinding) readable() bool {
	return b.mode == "read_only" || b.mode == "write_enabled"
}

func readScheduleAccount(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string, lock bool) (scheduleAccountBinding, error) {
	var binding scheduleAccountBinding
	query := `SELECT provider,COALESCE(remote_identity,''),mode,credential_revision FROM cmp_cloud_accounts WHERE (tenant_id,project_id,account_id)=($1,$2,$3)`
	if lock {
		query += " FOR SHARE"
	}
	err := tx.QueryRowContext(ctx, query, actor.Tenant, actor.Project, account).
		Scan(&binding.provider, &binding.remoteIdentity, &binding.mode, &binding.credentialRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return scheduleAccountBinding{}, identity.ErrForbidden
	}
	if err != nil {
		return scheduleAccountBinding{}, err
	}
	switch binding.provider {
	case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS, provider.Redfish, provider.KubernetesSite:
		return binding, nil
	default:
		return scheduleAccountBinding{}, identity.ErrForbidden
	}
}

func scanSchedule(row interface{ Scan(...any) error }, credentialRevision int64) (Schedule, error) {
	var item Schedule
	var failedRevision sql.NullInt64
	err := row.Scan(&item.ID, &item.Region, &item.Kind, &item.TargetID, &item.Interval, &item.Enabled, &item.AlertOnFinding, &item.Revision,
		&item.NextAt, &item.Failures, &item.LastOutcome, &item.LastFinished, &item.BucketBatchRejected, &item.LastFailureReason, &failedRevision)
	if !failedRevision.Valid || failedRevision.Int64 != credentialRevision {
		item.Failures = 0
		item.LastFailureReason = ""
	}
	return item, err
}

func (s Store) ListSchedules(ctx context.Context, token string, scope identity.Scope, account string,
	after int64, limit int) (identity.AccountPage[Schedule], error) {
	if after < 0 || limit < 1 || limit > 100 {
		return identity.AccountPage[Schedule]{}, identity.ErrAccountInvalid
	}
	page := identity.AccountPage[Schedule]{Items: make([]Schedule, 0, limit)}
	err := s.scheduleAccount(ctx, token, scope, account, false, func(tx *sql.Tx, actor identity.Scope, binding scheduleAccountBinding) error {
		rows, err := tx.QueryContext(ctx, "SELECT "+scheduleFields+`
			FROM cmp_inventory_schedules AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
			WHERE (s.tenant_id,a.project_id,s.account_id)=($1,$2,$3) AND `+manageableSchedule+` AND s.schedule_id>$4
			ORDER BY s.schedule_id LIMIT $5`, actor.Tenant, actor.Project, account, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			if len(page.Items) == limit {
				page.Next = page.Items[limit-1].ID
				break
			}
			item, err := scanSchedule(rows, binding.credentialRevision)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, item)
		}
		return rows.Err()
	})
	return page, err
}
