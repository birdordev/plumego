package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const NativeProjectHistoryMigration = "0405_local_native_project_history"
const nativeProjectPageSize = 50
const nativeProjectScope = operationScope + ` AND plan->>'kind'='site-project-release'`
const nativeProjectHistoryScope = nativeProjectScope + ` AND (plan->>'target') COLLATE "C"=$4`

type NativeProjectSummary struct {
	Name        string                       `json:"name"`
	Observation *delivery.ProjectObservation `json:"observation,omitempty"`
}

type NativeProjectPage struct {
	Items      []NativeProjectSummary `json:"items"`
	Next       string                 `json:"next,omitempty"`
	Status     string                 `json:"connector_status"`
	ObservedAt *time.Time             `json:"observed_at,omitempty"`
}

type NativeProjectDetail struct {
	NativeProjectSummary
	Status         string                  `json:"connector_status"`
	ObservedAt     *time.Time              `json:"observed_at,omitempty"`
	LifecycleState string                  `json:"lifecycle_state,omitempty"`
	Protection     nativeProjectProtection `json:"protection"`
	Releases       OperationPage           `json:"releases"`
}

func (s Store) ListNativeProjects(ctx context.Context, token string, scope identity.Scope, connector, after string) (NativeProjectPage, error) {
	result := NativeProjectPage{Items: make([]NativeProjectSummary, 0, nativeProjectPageSize)}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		snapshot, err := readSnapshot(ctx, tx, scope, connector)
		if err != nil {
			return err
		}
		result.Status, result.ObservedAt = snapshot.Status, snapshot.ObservedAt
		entries := make(map[string]*delivery.ProjectObservation)
		for _, resource := range snapshot.Resources {
			if resource.Kind == nativeProjectKind && resource.Name > after {
				entries[resource.Name] = resource.Project
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT (plan->>'target') COLLATE "C" AS name
			FROM cmp_local_operations`+nativeProjectScope+` AND (plan->>'target') COLLATE "C">$4
			ORDER BY name LIMIT $5`, scope.Tenant, scope.Project, connector, after, nativeProjectPageSize+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			if _, exists := entries[name]; !exists {
				entries[name] = nil
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		names := make([]string, 0, len(entries))
		for name := range entries {
			names = append(names, name)
		}
		slices.Sort(names)
		if len(names) > nativeProjectPageSize {
			names = names[:nativeProjectPageSize]
			result.Next = names[len(names)-1]
		}
		for _, name := range names {
			result.Items = append(result.Items, NativeProjectSummary{Name: name, Observation: entries[name]})
		}
		return nil
	})
	return result, err
}

func (s Store) GetNativeProject(ctx context.Context, token string, scope identity.Scope, connector, name, before string) (NativeProjectDetail, error) {
	result := NativeProjectDetail{NativeProjectSummary: NativeProjectSummary{Name: name}}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) error {
		snapshot, err := readSnapshot(ctx, tx, scope, connector)
		if err != nil {
			return err
		}
		result.Status, result.ObservedAt = snapshot.Status, snapshot.ObservedAt
		for _, resource := range snapshot.Resources {
			if resource.Kind == nativeProjectKind && resource.Name == name {
				result.Observation = resource.Project
				break
			}
		}
		result.Releases, err = readNativeReleaseHistory(ctx, tx, scope, connector, name, before)
		if err != nil {
			return err
		}
		if result.Observation == nil {
			if len(result.Releases.Items) == 0 && before == "" {
				return ErrMissing
			}
			result.LifecycleState, err = readNativeProjectLifecycle(ctx, tx, scope, connector, name)
			if err != nil {
				return err
			}
		}
		result.Protection, err = readProjectProtection(ctx, tx, scope, connector, name)
		return err
	})
	return result, err
}

func readNativeProjectLifecycle(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, name string) (string, error) {
	var state string
	err := tx.QueryRowContext(ctx, `SELECT CASE plan->>'action'
			WHEN 'retire' THEN 'retired'
			WHEN 'reclaim' THEN 'reclaimed'
			WHEN 'reclaim-data' THEN 'data_reclaimed'
			ELSE '' END
		FROM cmp_local_operations`+nativeProjectHistoryScope+`
		AND status='succeeded' AND receipt->>'status'='succeeded'
		AND (plan->>'action',receipt->>'state') IN (
			('retire','retired'),('reclaim','reclaimed'),('reclaim-data','data_reclaimed'),
			('register','registered'),('deploy','running'),('rollback','running')
		)
		ORDER BY created_at DESC,operation_id COLLATE "C" DESC LIMIT 1`, scope.Tenant, scope.Project, connector, name).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return state, err
}

func readNativeReleaseHistory(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, name, before string) (_ OperationPage, retErr error) {
	page := OperationPage{Items: make([]Operation, 0, nativeProjectPageSize)}
	query := `SELECT ` + operationFields + ` FROM cmp_local_operations` + nativeProjectHistoryScope
	args := []any{scope.Tenant, scope.Project, connector, name, nativeProjectPageSize + 1}
	if before != "" {
		var created time.Time
		err := tx.QueryRowContext(ctx, `SELECT created_at FROM cmp_local_operations`+nativeProjectHistoryScope+
			` AND operation_id=$5`, scope.Tenant, scope.Project, connector, name, before).Scan(&created)
		if errors.Is(err, sql.ErrNoRows) {
			return page, ErrInvalid
		}
		if err != nil {
			return page, err
		}
		query += ` AND (created_at,operation_id COLLATE "C")<($6,$7)`
		args = append(args, created, before)
	}
	rows, err := tx.QueryContext(ctx, query+` ORDER BY created_at DESC,operation_id COLLATE "C" DESC LIMIT $5`, args...)
	if err != nil {
		return page, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		if len(page.Items) == nativeProjectPageSize {
			page.Next = page.Items[len(page.Items)-1].ID
			break
		}
		item, err := scanOperation(rows)
		if err != nil {
			return page, err
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}
