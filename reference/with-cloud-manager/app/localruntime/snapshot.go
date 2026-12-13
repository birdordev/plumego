package localruntime

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"math"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

func (s Store) List(ctx context.Context, token string, scope identity.Scope, after string) (Page, error) {
	const limit = 50
	page := Page{Items: make([]Connector, 0, limit)}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		rows, err := tx.QueryContext(ctx, `SELECT `+fields+` FROM cmp_local_connectors`+scopeCondition+
			` AND connector_id COLLATE "C">$3 ORDER BY connector_id COLLATE "C" LIMIT $4`, scope.Tenant, scope.Project, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(page.Items) == limit {
				page.Next = page.Items[limit-1].ID
				break
			}
			value, err := scanConnector(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, value)
		}
		return rows.Err()
	})
	return page, err
}

func (s Store) Get(ctx context.Context, token string, scope identity.Scope, id string) (Snapshot, error) {
	var result Snapshot
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) error {
		var err error
		result, err = readSnapshot(ctx, tx, scope, id)
		return err
	})
	return result, err
}

func readSnapshot(ctx context.Context, tx *sql.Tx, scope identity.Scope, id string) (Snapshot, error) {
	var raw []byte
	connector, err := scanConnector(tx.QueryRowContext(ctx, `SELECT `+fields+`,resources FROM cmp_local_connectors`+
		scopeCondition+` AND connector_id=$3`, scope.Tenant, scope.Project, id), &raw)
	if err != nil {
		return Snapshot{}, err
	}
	result := Snapshot{Connector: connector, Resources: []Resource{}}
	if raw != nil {
		err = json.Unmarshal(raw, &result.Resources)
	}
	return result, err
}

func (s Store) Binding(ctx context.Context, token string, scope identity.Scope, id string) (Connector, error) {
	if token == "" {
		return Connector{}, identity.ErrUnauthenticated
	}
	var result Connector
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		var err error
		result, err = scanConnector(tx.QueryRowContext(ctx, `SELECT `+fields+` FROM cmp_local_connectors`+
			scopeCondition+` AND connector_id=$3 AND agent_id=$4 AND revoked_at IS NULL`,
			scope.Tenant, scope.Project, id, actor.Principal))
		if errors.Is(err, ErrMissing) {
			return identity.ErrForbidden
		}
		return err
	})
	return result, err
}

func (s Store) Publish(ctx context.Context, token string, scope identity.Scope, id string, report Report) (Connector, error) {
	if token == "" {
		return Connector{}, identity.ErrUnauthenticated
	}
	if !report.valid() {
		return Connector{}, ErrInvalid
	}
	data, err := json.Marshal(report)
	if err != nil || len(data) > MaxReportBytes {
		return Connector{}, ErrInvalid
	}
	digest := sha256.Sum256(data)
	var resources *string
	if report.Resources != nil {
		raw, err := json.Marshal(report.Resources)
		if err != nil {
			return Connector{}, err
		}
		value := string(raw)
		resources = &value
	}
	var result Connector
	err = dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectPermission(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.View)
		if err != nil {
			return err
		}
		if member.Role != "viewer" {
			return identity.ErrForbidden
		}
		var same bool
		var previous []byte
		current, err := scanConnector(tx.QueryRowContext(ctx, `SELECT `+fields+`,COALESCE(report_digest=$5,false),
			CASE WHEN $6::boolean THEN resources END
			FROM cmp_local_connectors`+scopeCondition+` AND connector_id=$3 AND agent_id=$4 FOR UPDATE`,
			scope.Tenant, scope.Project, id, actor.Principal, digest[:], report.Resources != nil), &same, &previous)
		if errors.Is(err, ErrMissing) || current.Status == "revoked" {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		if current.Sequence == report.Sequence && same {
			result = current
			return nil
		}
		if current.Sequence == math.MaxInt64 || report.Sequence != current.Sequence+1 {
			return ErrConflict
		}
		result, err = scanConnector(tx.QueryRowContext(ctx, `UPDATE cmp_local_connectors SET
			sequence=$4,report_digest=$5,last_seen_at=statement_timestamp(),
			resources=COALESCE($6::jsonb,resources),
			observed_at=CASE WHEN $6::jsonb IS NULL THEN observed_at ELSE statement_timestamp() END`+
			scopeCondition+` AND connector_id=$3 RETURNING `+fields, scope.Tenant, scope.Project, id, report.Sequence, digest[:], resources))
		if err != nil {
			return err
		}
		if result.LastSeenAt == nil {
			return errObservation
		}
		events := heartbeatDiagnostics(id, current.LastSeenAt, *result.LastSeenAt)
		if report.Resources != nil {
			var prior []Resource
			if previous != nil {
				if err := json.Unmarshal(previous, &prior); err != nil {
					return err
				}
			}
			if result.ObservedAt == nil {
				return errObservation
			}
			events = append(events, resourceDiagnostics(prior, *report.Resources, *result.ObservedAt)...)
			if err := appendHostHistory(ctx, tx, scope, id, report, *result.ObservedAt); err != nil {
				return err
			}
		}
		return appendDiagnosticObservations(ctx, tx, scope, id, events)
	})
	return result, err
}
