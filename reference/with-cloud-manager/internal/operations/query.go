package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

var ErrInvalidQuery = errors.New("invalid operation query")

const DefaultOperationPageSize = 50
const PendingReview = "pending"

type Query struct {
	Account    string
	Region     string
	Kind       provider.Kind
	Action     string
	Status     string
	QueueIssue string
	Review     string
	Cursor     string
	Limit      int
}

type OperationPage struct {
	Items []Operation `json:"items"`
	Next  string      `json:"next,omitempty"`
}

type operationPosition struct {
	Filter string    `json:"filter"`
	Time   time.Time `json:"time"`
	ID     string    `json:"id"`
	Timed  bool      `json:"timed,omitempty"`
}

func queryPosition(scope identity.Scope, q Query) (operationPosition, error) {
	if q.Limit < 1 || q.Limit > 100 || len(q.Cursor) > 1024 ||
		(q.Account != "" && !operationKey.MatchString(q.Account)) ||
		(q.Region != "" && !operationKey.MatchString(q.Region)) ||
		(q.Action != "" && !operationKey.MatchString(q.Action)) {
		return operationPosition{}, ErrInvalidQuery
	}
	switch q.Status {
	case "", "awaiting_approval", "queued", "applying", "observing", "succeeded", "failed", "needs_review":
	default:
		return operationPosition{}, ErrInvalidQuery
	}
	switch q.Kind {
	case "", provider.Instance, provider.Network, provider.Subnet, provider.SecurityGroup, provider.SecurityGroupRule, provider.ElasticIP, provider.Snapshot, provider.Volume, provider.Image, provider.LoadBalancer, provider.DNSZone, provider.KubernetesCluster, provider.DatabaseInstance, provider.CacheInstance:
	default:
		return operationPosition{}, ErrInvalidQuery
	}
	filters := []string{scope.Tenant, scope.Project, q.Account, q.Region, string(q.Kind), q.Action, q.Status}
	switch q.QueueIssue {
	case "":
	case "anomaly", "overdue_recovery":
		filters = append(filters, q.QueueIssue)
	default:
		return operationPosition{}, ErrInvalidQuery
	}
	if q.Review != "" {
		if q.Review != PendingReview || q.QueueIssue != "" || q.Status != "" {
			return operationPosition{}, ErrInvalidQuery
		}
		filters = append(filters, "review", q.Review, scope.Principal)
	}
	return readOperationPosition(filters, q.Cursor, q.Review != "")
}

func readOperationPosition(filters []string, cursor string, allowTimed bool) (operationPosition, error) {
	keys, err := json.Marshal(filters)
	if err != nil {
		return operationPosition{}, err
	}
	hash := sha256.Sum256(keys)
	filter := base64.RawURLEncoding.EncodeToString(hash[:])
	if cursor == "" {
		return operationPosition{Filter: filter}, nil
	}
	var p operationPosition
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	if err != nil || json.Unmarshal(raw, &p) != nil || p.Filter != filter || p.Time.IsZero() || !operationKey.MatchString(p.ID) ||
		(p.Timed && !allowTimed) {
		return operationPosition{}, ErrInvalidQuery
	}
	return p, nil
}

func (s Store) List(ctx context.Context, token string, scope identity.Scope, q Query) (OperationPage, error) {
	validation := q
	permission := identity.View
	if q.Review != "" {
		validation.Cursor = ""
		permission = identity.Approve
	}
	p, err := queryPosition(scope, validation)
	if err != nil {
		return OperationPage{}, err
	}
	page := OperationPage{Items: make([]Operation, 0, q.Limit)}
	err = dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, scope, permission)
		if err != nil {
			return err
		}
		if q.Review != "" {
			position, err := queryPosition(actor, q)
			if err != nil {
				return err
			}
			return listPendingReviews(ctx, tx, actor, q, position, &page)
		}
		return listOperations(ctx, tx, actor, q, p, &page)
	})
	if err != nil {
		return OperationPage{}, err
	}
	return page, nil
}

func listOperations(ctx context.Context, tx *sql.Tx, actor identity.Scope, q Query, p operationPosition, page *OperationPage) (retErr error) {
	var statement strings.Builder
	args := []any{actor.Tenant, actor.Project}
	param := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	statement.WriteString("SELECT " + operationFields)
	if q.QueueIssue == "" {
		statement.WriteString(" FROM cmp_instance_operations AS o")
	} else {
		statement.WriteString(", finding.issue_reason FROM cmp_instance_operations AS o JOIN LATERAL (" +
			"SELECT issue_reason FROM cmp_operation_queue_snapshot AS q WHERE (q.tenant_id,q.project_id,q.operation_id)=" +
			"(o.tenant_id,o.project_id,o.operation_id) AND q.issue=" + param(q.QueueIssue) + ") AS finding ON true")
	}
	statement.WriteString(" WHERE (o.tenant_id,o.project_id)=($1,$2)")
	writeOperationFilters(&statement, q, param)
	if p.ID != "" {
		statement.WriteString(" AND (created_at,operation_id)<(" + param(p.Time) + "," + param(p.ID) + ")")
	}
	statement.WriteString(" ORDER BY created_at DESC,operation_id DESC LIMIT " + param(q.Limit+1))
	rows, err := tx.QueryContext(ctx, statement.String(), args...)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		if len(page.Items) == q.Limit {
			if err := page.setNext(p.Filter); err != nil {
				return err
			}
			break
		}
		var op Operation
		var extra []any
		if q.QueueIssue != "" {
			extra = []any{&op.QueueIssueReason}
		}
		if err := scanOperation(rows, &op, extra...); err != nil {
			return err
		}
		page.Items = append(page.Items, op)
	}
	return rows.Err()
}

func (page *OperationPage) setNext(filter string) error {
	last := page.Items[len(page.Items)-1]
	position := operationPosition{Filter: filter, Time: last.CreatedAt.UTC(), ID: last.ID}
	if last.ApprovalExpiresAt != nil {
		position.Time, position.Timed = last.ApprovalExpiresAt.UTC(), true
	}
	var err error
	page.Next, err = encodeOperationPosition(position)
	return err
}

func encodeOperationPosition(position operationPosition) (string, error) {
	encoded, err := json.Marshal(position)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(encoded), nil
}

func writeOperationFilters(statement *strings.Builder, q Query, param func(any) string) {
	for _, filter := range []struct{ column, value string }{
		{"account_id", q.Account}, {"region", q.Region}, {"resource_kind", string(q.Kind)}, {"action", q.Action}, {"status", q.Status},
	} {
		if filter.value != "" {
			statement.WriteString(" AND o." + filter.column + "=" + param(filter.value))
		}
	}
}
