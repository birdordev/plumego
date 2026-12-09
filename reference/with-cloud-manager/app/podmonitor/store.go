package podmonitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type Store struct {
	db      *sql.DB
	history *History
}

func NewStore(db *sql.DB) Store                    { return Store{db: db} }
func (s Store) WithHistory(history *History) Store { s.history = history; return s }

func Migrate(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, Migration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, DeltaMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, MetricsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, DiagnosticsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AlertsMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, OverviewMigration)
}

const scopeKey = `(s.tenant_id,s.project_id,s.cluster_id,s.namespace)=($1,$2,$3,$4)`
const scopeColumns = `s.cluster_id,s.namespace,s.site,s.connector_id,s.observed_at,
	CASE WHEN c.revoked_at IS NOT NULL THEN 'revoked'
	     WHEN s.observed_at IS NULL THEN 'pending'
	     WHEN s.observed_at < statement_timestamp()-interval '3 minutes' THEN 'stale'
	     ELSE 'current' END, (c.revoked_at IS NULL AND COALESCE(s.logs_at>=statement_timestamp()-interval '1 minute',false)),
	     COALESCE(s.published,0)`
const scopeJoin = ` FROM cmp_pod_monitor_scopes s JOIN cmp_local_connectors c USING(tenant_id,project_id,connector_id) `

func scanScope(row interface{ Scan(...any) error }) (Scope, error) {
	var result Scope
	err := row.Scan(&result.Cluster, &result.Namespace, &result.Site, &result.Connector, &result.Observed, &result.Source, &result.LogAvailable, &result.published)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrMissing
	}
	return result, err
}

func (s Store) read(ctx context.Context, token string, scope identity.Scope, fn func(*sql.Tx, identity.Scope) error) error {
	return dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		auth := identity.NewStore(tx)
		actor, err := auth.AuthenticateRequest(ctx, token)
		if err != nil {
			return err
		}
		if actor.Tenant != scope.Tenant {
			return identity.ErrForbidden
		}
		actor.Project = scope.Project
		if _, err := auth.AuthorizeProject(ctx, actor, identity.View); err != nil {
			return err
		}
		return fn(tx, actor)
	})
}

func readScope(ctx context.Context, tx *sql.Tx, scope identity.Scope, key Key) (Scope, error) {
	return scanScope(tx.QueryRowContext(ctx, `SELECT `+scopeColumns+scopeJoin+` WHERE `+scopeKey,
		scope.Tenant, scope.Project, key.Cluster, key.Namespace))
}

func (s Store) Bind(ctx context.Context, token string, scope identity.Scope, input Scope) (Scope, error) {
	if !(Key{Cluster: input.Cluster, Namespace: input.Namespace}).Valid() ||
		!provider.ValidWorkloadUID(input.Connector) || !provider.ValidWorkloadNamespace(input.Site) ||
		input.Source != "" || input.Observed != nil || input.LogAvailable {
		return Scope{}, ErrInvalid
	}
	var result Scope
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		insert, err := tx.ExecContext(ctx, `INSERT INTO cmp_pod_monitor_scopes
			(tenant_id,project_id,cluster_id,namespace,site,connector_id)
			SELECT tenant_id,project_id,$3,$4,$5,connector_id FROM cmp_local_connectors
			WHERE (tenant_id,project_id,connector_id)=($1,$2,$6) AND revoked_at IS NULL
			ON CONFLICT DO NOTHING`, scope.Tenant, scope.Project, input.Cluster, input.Namespace, input.Site, input.Connector)
		if err != nil {
			return err
		}
		result, err = readScope(ctx, tx, scope, Key{Cluster: input.Cluster, Namespace: input.Namespace})
		if errors.Is(err, ErrMissing) || err == nil && (result.Connector != input.Connector || result.Site != input.Site || result.Source == "revoked") {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		count, err := insert.RowsAffected()
		if err != nil || count == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
			(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
			VALUES ($1,$2,'project_access','pod_monitor_scope_bound',$3,'pod_monitor_scope','',$4,'accepted',clock_timestamp())`,
			scope.Tenant, scope.Project, input.Cluster+"/"+input.Namespace, actor.Principal)
		return err
	})
	return result, err
}

func (s Store) Scopes(ctx context.Context, token string, scope identity.Scope, cluster, namespace, connector string) (ScopePage, error) {
	page := ScopePage{Items: []Scope{}}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		rows, err := tx.QueryContext(ctx, `SELECT `+scopeColumns+scopeJoin+`
			WHERE (s.tenant_id,s.project_id)=($1,$2) AND (s.cluster_id,s.namespace)>($3,$4) AND ($5='' OR s.connector_id=$5)
			ORDER BY s.cluster_id,s.namespace LIMIT 101`, scope.Tenant, scope.Project, cluster, namespace, connector)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(page.Items) == 100 {
				last := page.Items[99]
				page.NextCluster, page.NextNamespace = last.Cluster, last.Namespace
				break
			}
			item, err := scanScope(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, item)
		}
		return rows.Err()
	})
	return page, err
}

const podJoin = ` FROM cmp_pod_monitor_pods p JOIN cmp_pod_monitor_scopes s USING(tenant_id,project_id,cluster_id,namespace)
	WHERE ` + scopeKey + ` AND p.generation=s.published `

func (s Store) Pods(ctx context.Context, token string, scope identity.Scope, query Query) (Page, error) {
	page := Page{Items: []Item{}}
	order, err := podOrdering(query.Sort)
	if err != nil {
		return page, err
	}
	fingerprint := podPageFingerprint(scope, query)
	cursor, err := readPodPageCursor(query.After, fingerprint)
	if err != nil {
		return page, err
	}
	err = s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		var err error
		page.Scope, err = readScope(ctx, tx, scope, query.Key)
		if err != nil {
			return err
		}
		if query.After != "" && cursor.generation != page.Scope.published {
			return ErrConflict
		}
		rows, err := tx.QueryContext(ctx, `SELECT p.document,p.state`+podJoin+`
			AND (`+order+`,p.uid)>($5,$6) AND ($7='' OR p.state=$7) AND ($8='' OR p.node=$8)
			AND ($9='' OR strpos(p.name,lower($9))>0) AND ($10='' OR p.uid=$10)
			AND ($11='' OR p.document#>>'{owner,uid}'=$11) ORDER BY `+order+`,p.uid LIMIT $12`,
			scope.Tenant, scope.Project, query.Cluster, query.Namespace, cursor.value, cursor.uid,
			query.State, query.Node, query.Search, query.UID, query.Owner, query.Limit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(page.Items) == query.Limit {
				item := page.Items[query.Limit-1]
				page.Next = writePodPageCursor(page.Scope.published, fingerprint, podSortValue(query.Sort, item), item.UID)
				break
			}
			item, err := scanPod(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		return readUsage(ctx, tx, scope, query.Key, page.Items, nil)
	})
	return page, err
}

func (s Store) Pod(ctx context.Context, token string, scope identity.Scope, key Key, uid string) (Detail, error) {
	var result Detail
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) error {
		var err error
		result.Scope, err = readScope(ctx, tx, scope, key)
		if err != nil {
			return err
		}
		result.Scope.HistoryAvailable = s.history.source(scope, key) != ""
		result.Pod, err = scanPod(tx.QueryRowContext(ctx, `SELECT p.document,p.state`+podJoin+` AND p.uid=$5`,
			scope.Tenant, scope.Project, key.Cluster, key.Namespace, uid))
		if err != nil {
			return err
		}
		return readUsage(ctx, tx, scope, key, nil, &result)
	})
	return result, err
}

func scanPod(row interface{ Scan(...any) error }) (Item, error) {
	var item Item
	var data []byte
	if err := row.Scan(&data, &item.State); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrMissing
		}
		return item, err
	}
	err := json.Unmarshal(data, &item.MonitoredPod)
	return item, err
}
