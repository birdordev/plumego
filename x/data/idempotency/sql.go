package idempotency

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectMySQL    Dialect = "mysql"
)

type SQLConfig struct {
	Dialect        Dialect
	Table          string
	Now            func() time.Time
	DuplicateError func(error) bool
}

func DefaultSQLConfig() SQLConfig {
	return SQLConfig{
		Dialect: DialectPostgres,
		Table:   "idempotency_keys",
		Now:     time.Now,
	}
}

// SQLStore trims surrounding whitespace from keys for all operations. Existing
// rows written with noncanonical keys are left for an explicit data migration.
type SQLStore struct {
	db  *sql.DB
	cfg SQLConfig
	now func() time.Time
}

func NewSQLStore(db *sql.DB, cfg SQLConfig) *SQLStore {
	if cfg.Dialect == "" {
		cfg.Dialect = DialectPostgres
	}
	if cfg.Table == "" {
		cfg.Table = "idempotency_keys"
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &SQLStore{db: db, cfg: cfg, now: cfg.Now}
}

func (s *SQLStore) Get(ctx context.Context, key string) (Record, bool, error) {
	if s == nil || s.db == nil {
		return Record{}, false, ErrNotFound
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Record{}, false, ErrInvalidKey
	}

	table, err := s.tableName()
	if err != nil {
		return Record{}, false, err
	}

	query := fmt.Sprintf("SELECT %[1]s, request_hash, status, response, created_at, updated_at, expires_at FROM %[2]s WHERE %[1]s = %[3]s", s.keyColumn(), table, s.placeholder(1))
	row := s.db.QueryRowContext(ctx, query, key)

	var rec Record
	var status string
	var expiresAt sql.NullTime
	if err := row.Scan(&rec.Key, &rec.RequestHash, &status, &rec.Response, &rec.CreatedAt, &rec.UpdatedAt, &expiresAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Record{}, false, nil
		}
		return Record{}, false, err
	}
	if expiresAt.Valid {
		rec.ExpiresAt = expiresAt.Time
	}
	rec.Status = logicalStatus(Status(status))

	if !rec.ExpiresAt.IsZero() {
		now := s.now().UTC()
		if !rec.ExpiresAt.After(now) {
			// A concurrent claim may already have replaced the expired row.
			_ = s.deleteExpired(ctx, table, key, now)
			return Record{}, false, nil
		}
	}

	return rec, true, nil
}

// PutIfAbsent reclaims expired keys. Concurrent inserts are arbitrated by the
// database's unique key constraint.
func (s *SQLStore) PutIfAbsent(ctx context.Context, record Record) (bool, error) {
	if logicalStatus(record.Status) != record.Status {
		return false, ErrInvalidRecord
	}
	return s.insert(ctx, record)
}

func (s *SQLStore) insert(ctx context.Context, record Record) (bool, error) {
	if s == nil || s.db == nil {
		return false, ErrNotFound
	}
	record.Key = strings.TrimSpace(record.Key)
	if record.Key == "" {
		return false, ErrInvalidKey
	}
	now := s.now().UTC()
	if !record.ExpiresAt.IsZero() && !record.ExpiresAt.After(now) {
		return false, ErrExpired
	}
	if record.CreatedAt.IsZero() {
		record.CreatedAt = now
	}
	record.UpdatedAt = now
	if record.Status == "" {
		record.Status = StatusInProgress
	}

	table, err := s.tableName()
	if err != nil {
		return false, err
	}
	if err := s.deleteExpired(ctx, table, record.Key, now); err != nil {
		return false, fmt.Errorf("reclaim expired idempotency key: %w", err)
	}
	query, args := s.insertStatement(table, record)
	_, err = s.db.ExecContext(ctx, query, args...)
	if err == nil {
		return true, nil
	}
	if !s.isDuplicateError(err) {
		return false, err
	}
	// A unique violation may belong to another index. Only a live claim
	// for this exact key justifies suppressing the insert error.
	existing, found, readErr := s.Get(ctx, record.Key)
	if readErr != nil {
		return false, errors.Join(err, fmt.Errorf("confirm idempotency claim: %w", readErr))
	}
	if !found || existing.Key != record.Key {
		return false, err
	}
	return false, nil
}

func (s *SQLStore) Complete(ctx context.Context, key string, response []byte) error {
	return s.complete(ctx, key, StatusInProgress, response)
}

func (s *SQLStore) complete(ctx context.Context, key string, expected Status, response []byte) error {
	if s == nil || s.db == nil {
		return ErrNotFound
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return ErrInvalidKey
	}

	now := s.now().UTC()
	table, err := s.tableName()
	if err != nil {
		return err
	}

	query := fmt.Sprintf(
		"UPDATE %s SET status = %s, response = %s, updated_at = %s WHERE %s = %s AND status = %s AND (expires_at IS NULL OR expires_at > %s)",
		table,
		s.placeholder(1),
		s.placeholder(2),
		s.placeholder(3),
		s.keyColumn(),
		s.placeholder(4),
		s.placeholder(5),
		s.placeholder(6),
	)
	res, err := s.db.ExecContext(ctx, query, StatusCompleted, response, now, key, string(expected), now)
	if err != nil {
		return err
	}
	return requireMutation(res)
}

func (s *SQLStore) Delete(ctx context.Context, key string) error {
	return s.remove(ctx, key, "")
}

func (s *SQLStore) remove(ctx context.Context, key string, expected Status) error {
	if s == nil || s.db == nil {
		return ErrNotFound
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return ErrInvalidKey
	}

	table, err := s.tableName()
	if err != nil {
		return err
	}

	query := fmt.Sprintf("DELETE FROM %s WHERE %s = %s", table, s.keyColumn(), s.placeholder(1))
	args := []any{key}
	if expected != "" {
		query += " AND status = " + s.placeholder(2) + " AND expires_at > " + s.placeholder(3)
		args = append(args, string(expected), s.now().UTC())
	} else {
		query += " AND status NOT LIKE " + s.placeholder(2)
		args = append(args, claimPrefix+"%")
	}
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	return requireMutation(res)
}

func requireMutation(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLStore) deleteExpired(ctx context.Context, table, key string, cutoff time.Time) error {
	query := fmt.Sprintf("DELETE FROM %s WHERE %s = %s AND expires_at <= %s", table, s.keyColumn(), s.placeholder(1), s.placeholder(2))
	_, err := s.db.ExecContext(ctx, query, key, cutoff)
	return err
}

func (s *SQLStore) insertStatement(table string, record Record) (string, []any) {
	cols := []string{s.keyColumn(), "request_hash", "status", "response", "created_at", "updated_at", "expires_at"}
	placeholders := make([]string, 0, len(cols))
	args := make([]any, 0, len(cols))
	for i := range cols {
		placeholders = append(placeholders, s.placeholder(i+1))
	}
	args = append(args, record.Key, record.RequestHash, string(record.Status), record.Response, record.CreatedAt.UTC(), record.UpdatedAt.UTC(), nullTime(record.ExpiresAt.UTC()))
	query := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", table, strings.Join(cols, ", "), strings.Join(placeholders, ", "))
	return query, args
}

func (s *SQLStore) keyColumn() string {
	if s.cfg.Dialect == DialectMySQL {
		return "`key`"
	}
	return "key"
}

func (s *SQLStore) placeholder(idx int) string {
	if s.cfg.Dialect == DialectPostgres {
		return fmt.Sprintf("$%d", idx)
	}
	return "?"
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func isDuplicateError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate key") || strings.Contains(msg, "duplicate entry") ||
		strings.Contains(msg, "unique constraint")
}

func (s *SQLStore) isDuplicateError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrNoRows) || errors.Is(err, sql.ErrConnDone) {
		return false
	}
	if s != nil && s.cfg.DuplicateError != nil && s.cfg.DuplicateError(err) {
		return true
	}
	var state interface{ SQLState() string }
	if errors.As(err, &state) {
		return state.SQLState() == "23505"
	}
	return isDuplicateError(err)
}

func (s *SQLStore) tableName() (string, error) {
	table := strings.TrimSpace(s.cfg.Table)
	if table == "" {
		table = "idempotency_keys"
	}
	if !validSQLIdentifierPath(table) {
		return "", fmt.Errorf("idempotency: invalid table name %s", strconv.Quote(table))
	}
	return table, nil
}

func validSQLIdentifierPath(value string) bool {
	parts := strings.Split(value, ".")
	for _, part := range parts {
		if !validSQLIdentifier(part) {
			return false
		}
	}
	return true
}

func validSQLIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for i, r := range value {
		if r == '_' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') {
			continue
		}
		if i > 0 && '0' <= r && r <= '9' {
			continue
		}
		return false
	}
	return true
}
