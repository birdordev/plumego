package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
)

type reservationTarget struct {
	tenant string
	taskID string
}

// Reserve 领取可执行的任务，默认在同一事务内清理过期任务。
// 清理失败会回滚领取。PostgreSQL 跳过已锁定的过期任务，由后续领取继续清理。
func (s *SQLStore) Reserve(ctx context.Context, opts mq.ReserveOptions) ([]mq.Task, error) {
	return s.reserve(ctx, opts, reservationTarget{})
}

// ReserveTenant claims and cleans tasks for one tenant in an atomic reservation transaction.
func (s *SQLStore) ReserveTenant(ctx context.Context, opts mq.ReserveOptions, tenant string) ([]mq.Task, error) {
	if tenant == "" {
		return nil, errors.New("task reservation requires a tenant")
	}
	return s.reserve(ctx, opts, reservationTarget{tenant: tenant})
}

// ReserveTenantTask 仅对指定租户和任务执行领取与事务内过期清理，并沿用现有租约、池范围和阻塞条件。
func (s *SQLStore) ReserveTenantTask(ctx context.Context, opts mq.ReserveOptions, tenant, taskID string) ([]mq.Task, error) {
	if tenant == "" || taskID == "" {
		return nil, errors.New("targeted reservation requires a tenant and task ID")
	}
	return s.reserve(ctx, opts, reservationTarget{tenant: tenant, taskID: taskID})
}

func (s *SQLStore) reserve(ctx context.Context, opts mq.ReserveOptions, target reservationTarget) ([]mq.Task, error) {
	if s == nil || s.db == nil {
		return nil, mq.ErrNotInitialized
	}
	if opts.Limit <= 0 {
		return nil, nil
	}

	now := opts.Now
	if now.IsZero() {
		now = s.nowFunc()
	}
	if opts.Lease <= 0 {
		opts.Lease = mq.DefaultLeaseDuration
	}
	leaseUntil := now.Add(opts.Lease)

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if !s.cfg.DeferredExpiration || s.cfg.Dialect != DialectPostgres {
		if err := s.expireUnavailable(ctx, tx, now, target); err != nil {
			return nil, fmt.Errorf("expire unavailable tasks: %w", err)
		}
	}

	rotate := s.cfg.Dialect == DialectPostgres && s.cfg.TenantRotationTable != "" && target.tenant == ""
	tasks, err := s.reserveTasks(ctx, tx, opts, now, leaseUntil, target, rotate)
	if err == nil && rotate && len(tasks) == 0 {
		tasks, err = s.reserveTasks(ctx, tx, opts, now, leaseUntil, target, false)
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return tasks, nil
}

func (s *SQLStore) reserveTasks(ctx context.Context, tx *sql.Tx, opts mq.ReserveOptions, now, leaseUntil time.Time, target reservationTarget, rotate bool) ([]mq.Task, error) {
	selectQuery, nextTenant, selectArgs := s.buildReserveSelect(opts, now, target, rotate)
	var rows *sql.Rows
	var capacity int
	var err error
	if s.cfg.Dialect == DialectPostgres {
		const columns = "id, topic, tenant_id, payload, meta, priority, dedupe_key, available_at, expires_at, attempts, max_attempts, lease_owner, lease_until, created_at, updated_at"
		i := len(selectArgs) + 1
		output := "SELECT * FROM reserved ORDER BY " + reserveOrder
		if s.cfg.PriorityAging > 0 {
			output = "SELECT reserved.* FROM reserved JOIN eligible USING(id) ORDER BY " + reserveAgedOrder("eligible.ready_at")
		}
		query := fmt.Sprintf("WITH %seligible AS (%s), reserved AS (UPDATE %s SET status = %s, lease_owner = %s, lease_until = %s, attempts = attempts + 1, updated_at = %s WHERE id IN (SELECT id FROM eligible) RETURNING %s)",
			nextTenant, selectQuery, s.cfg.Table, s.placeholder(i), s.placeholder(i+1), s.placeholder(i+2), s.placeholder(i+3), columns)
		if rotate {
			// Advancing the cursor must not depend on reserved being non-empty: if the
			// selected tenant's tasks are all held by other workers via SKIP LOCKED or a
			// long lease (reserved empty), its turn still moves on. Otherwise the cursor
			// stays pinned on a tenant that has work but cannot be claimed under sustained
			// contention and rotation fairness degrades to a single tenant.
			query += ", advanced AS (UPDATE " + s.cfg.TenantRotationTable + " SET last_turn=DEFAULT" +
				" WHERE tenant_id=(SELECT tenant_id FROM next_tenant))"
		}
		selectArgs = append(selectArgs, mq.TaskStatusLeased, opts.ConsumerID, leaseUntil, now)
		rows, err = tx.QueryContext(ctx, query+" "+output, selectArgs...)
		capacity = min(opts.Limit, 64)
	} else {
		rows, capacity, err = s.reserveAndRead(ctx, tx, selectQuery, selectArgs, opts, now, leaseUntil)
	}
	if err != nil {
		return nil, err
	}

	if rows == nil {
		return nil, nil
	}
	defer func() { _ = rows.Close() }()

	tasks := make([]mq.Task, 0, capacity)
	for rows.Next() {
		task, scanErr := scanTask(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		tasks = append(tasks, task)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return nil, nil
	}
	if s.attemptLogEnabled() {
		s.insertAttemptsBestEffort(ctx, tx, tasks, now)
	}
	return tasks, nil
}

// reserveAndRead uses separate statements for dialects without UPDATE RETURNING.
func (s *SQLStore) reserveAndRead(ctx context.Context, tx *sql.Tx, query string, args []any, opts mq.ReserveOptions, now, leaseUntil time.Time) (*sql.Rows, int, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}

	ids := make([]string, 0, min(opts.Limit, 64))
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			_ = rows.Close()
			return nil, 0, scanErr
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return nil, 0, err
	}
	_ = rows.Close()

	if len(ids) == 0 {
		return nil, 0, nil
	}

	updateQuery, updateArgs := s.buildReserveUpdate(ids, opts.ConsumerID, leaseUntil, now)
	if _, err = tx.ExecContext(ctx, updateQuery, updateArgs...); err != nil {
		return nil, 0, err
	}

	selectTasksQuery, selectTasksArgs := s.buildSelectTasks(ids)
	rows, err = tx.QueryContext(ctx, selectTasksQuery, selectTasksArgs...)
	if err != nil {
		return nil, 0, err
	}
	return rows, len(ids), nil
}

const reserveOrder = "priority DESC, created_at ASC, id ASC"

const reserveReadyTime = "GREATEST(created_at, available_at, lease_until)"

func reserveAgedOrder(readyTime string) string {
	// Aged tasks order by their eligibility time; unaged tasks keep strict priority.
	return "CASE WHEN " + readyTime + " <= $2 THEN 0 ELSE 1 END, CASE WHEN " +
		readyTime + " <= $2 THEN " + readyTime + " END ASC, " + reserveOrder
}

func (s *SQLStore) claimExclusion() string {
	if s.cfg.Dialect != DialectPostgres || s.cfg.BlockedClaimsTable == "" {
		return ""
	}
	return " AND NOT EXISTS (SELECT 1 FROM " + s.cfg.BlockedClaimsTable + " b WHERE b.task_id = " + s.cfg.Table + ".id)"
}

func (s *SQLStore) reservationScope() string {
	if s.cfg.Dialect != DialectPostgres || s.cfg.ReservationScopeTable == "" {
		return ""
	}
	return " AND EXISTS (SELECT 1 FROM " + s.cfg.ReservationScopeTable + " scope WHERE scope.task_id = " + s.cfg.Table + ".id)"
}

func (s *SQLStore) buildReserveSelect(opts mq.ReserveOptions, now time.Time, target reservationTarget, rotate bool) (string, string, []any) {
	aged := s.cfg.Dialect == DialectPostgres && s.cfg.PriorityAging > 0
	where, args := s.reservePredicate(opts, now, target, aged)
	var nextTenant string
	if rotate {
		nextTenant = fmt.Sprintf(`next_tenant AS (SELECT turn.tenant_id FROM %s AS turn
			WHERE EXISTS (SELECT 1 FROM %s WHERE %s AND %s.tenant_id=turn.tenant_id)
			ORDER BY turn.last_turn NULLS FIRST,turn.tenant_id LIMIT 1 FOR UPDATE OF turn SKIP LOCKED), `,
			s.cfg.TenantRotationTable, s.cfg.Table, where, s.cfg.Table)
		where += " AND tenant_id=(SELECT tenant_id FROM next_tenant)"
	}
	columns, order := "id", reserveOrder
	if aged {
		columns += ", " + reserveReadyTime + " AS ready_at"
		order = reserveAgedOrder(reserveReadyTime)
	}
	query := fmt.Sprintf("SELECT %s FROM %s WHERE %s ORDER BY %s LIMIT %s FOR UPDATE SKIP LOCKED",
		columns, s.cfg.Table, where, order, s.placeholder(len(args)+1))
	return query, nextTenant, append(args, opts.Limit)
}

func (s *SQLStore) reservePredicate(opts mq.ReserveOptions, now time.Time, target reservationTarget, aged bool) (string, []any) {
	args := make([]any, 0, 6+len(opts.Topics))
	var where string
	if s.cfg.Dialect == DialectPostgres {
		args = append(args, now)
		if aged {
			args = append(args, now.Add(-s.cfg.PriorityAging))
		}
		where = "(status = 'queued' OR (status = 'leased' AND lease_until <= $1)) AND available_at <= $1 AND (expires_at IS NULL OR expires_at > $1)"
	} else {
		where = fmt.Sprintf("(status = %s OR (status = %s AND lease_until <= %s)) AND available_at <= %s AND (expires_at IS NULL OR expires_at > %s)",
			s.placeholder(1), s.placeholder(2), s.placeholder(3), s.placeholder(4), s.placeholder(5))
		args = append(args, mq.TaskStatusQueued, mq.TaskStatusLeased, now, now, now)
	}

	if len(opts.Topics) > 0 {
		placeholders := make([]string, 0, len(opts.Topics))
		for _, topic := range opts.Topics {
			placeholders = append(placeholders, s.placeholder(len(args)+1))
			args = append(args, topic)
		}
		where += " AND topic IN (" + strings.Join(placeholders, ", ") + ")"
	}
	where, args = s.withReservationTarget(where, args, target)
	return where + s.reservationScope() + s.claimExclusion(), args
}

func (s *SQLStore) expireUnavailable(ctx context.Context, tx *sql.Tx, now time.Time, target reservationTarget) error {
	update := fmt.Sprintf("UPDATE %s SET status = %s, lease_owner = NULL, lease_until = NULL, updated_at = %s",
		s.cfg.Table, s.placeholder(1), s.placeholder(2))
	where := fmt.Sprintf("expires_at IS NOT NULL AND expires_at <= %s AND (status = %s OR (status = %s AND lease_until <= %s))",
		s.placeholder(3), s.placeholder(4), s.placeholder(5), s.placeholder(6))
	args := []any{mq.TaskStatusExpired, now, now, mq.TaskStatusQueued, mq.TaskStatusLeased, now}
	where, args = s.withReservationTarget(where, args, target)
	where += s.reservationScope()
	query := update + " WHERE " + where
	if s.cfg.Dialect == DialectPostgres {
		query = fmt.Sprintf(`WITH candidates AS (
			SELECT id FROM %s WHERE %s FOR UPDATE SKIP LOCKED
		) %s WHERE id IN (SELECT id FROM candidates)`, s.cfg.Table, where, update)
	}
	_, err := tx.ExecContext(ctx, query, args...)
	return err
}

func (s *SQLStore) withReservationTarget(query string, args []any, target reservationTarget) (string, []any) {
	if target.tenant != "" {
		query += " AND tenant_id = " + s.placeholder(len(args)+1)
		args = append(args, target.tenant)
	}
	if target.taskID != "" {
		query += " AND id = " + s.placeholder(len(args)+1)
		args = append(args, target.taskID)
	}
	return query, args
}

func (s *SQLStore) buildReserveUpdate(ids []string, consumerID string, leaseUntil, now time.Time) (string, []any) {
	args := make([]any, 0, 4+len(ids))
	idx := 1

	query := fmt.Sprintf("UPDATE %s SET status = %s, lease_owner = %s, lease_until = %s, attempts = attempts + 1, updated_at = %s WHERE id IN (", s.cfg.Table, s.placeholder(idx), s.placeholder(idx+1), s.placeholder(idx+2), s.placeholder(idx+3))
	args = append(args, mq.TaskStatusLeased, consumerID, leaseUntil, now)
	idx += 4

	placeholders := make([]string, 0, len(ids))
	for _, id := range ids {
		placeholders = append(placeholders, s.placeholder(idx))
		args = append(args, id)
		idx++
	}
	query += strings.Join(placeholders, ", ") + ")"

	return query, args
}

func (s *SQLStore) buildSelectTasks(ids []string) (string, []any) {
	cols := []string{
		"id", "topic", "tenant_id", "payload", "meta", "priority", "dedupe_key",
		"available_at", "expires_at", "attempts", "max_attempts", "lease_owner", "lease_until",
		"created_at", "updated_at",
	}
	args := make([]any, 0, len(ids))
	idx := 1
	placeholders := make([]string, 0, len(ids))
	for _, id := range ids {
		placeholders = append(placeholders, s.placeholder(idx))
		args = append(args, id)
		idx++
	}
	query := fmt.Sprintf("SELECT %s FROM %s WHERE id IN (%s) ORDER BY %s", strings.Join(cols, ", "), s.cfg.Table, strings.Join(placeholders, ", "), reserveOrder)
	return query, args
}
