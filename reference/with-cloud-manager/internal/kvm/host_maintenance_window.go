package kvm

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
)

type HostMaintenanceWindow struct {
	ID                 string     `json:"id"`
	StartedBy          string     `json:"started_by"`
	StartedAt          time.Time  `json:"started_at"`
	StartedRevision    int64      `json:"started_revision"`
	StartedGeneration  int64      `json:"started_generation"`
	StartInventory     time.Time  `json:"start_empty_inventory_at"`
	FinishedBy         *string    `json:"finished_by,omitempty"`
	FinishedAt         *time.Time `json:"finished_at,omitempty"`
	FinishedRevision   *int64     `json:"finished_revision,omitempty"`
	FinishedGeneration *int64     `json:"finished_generation,omitempty"`
	FinishInventory    *time.Time `json:"finish_empty_inventory_at,omitempty"`
}

const maintenanceWindowColumns = `maintenance_id,started_by,started_at,started_revision,started_generation,start_empty_inventory_at,
	finished_by,finished_at,finished_revision,finished_generation,finish_empty_inventory_at`

func scanMaintenanceWindow(row *sql.Row) (HostMaintenanceWindow, error) {
	var window HostMaintenanceWindow
	err := row.Scan(&window.ID, &window.StartedBy, &window.StartedAt, &window.StartedRevision, &window.StartedGeneration,
		&window.StartInventory, &window.FinishedBy, &window.FinishedAt, &window.FinishedRevision,
		&window.FinishedGeneration, &window.FinishInventory)
	return window, err
}

func readMaintenanceWindow(ctx context.Context, tx *sql.Tx, actor identity.Scope, site, host, id string) (HostMaintenanceWindow, error) {
	return scanMaintenanceWindow(tx.QueryRowContext(ctx, `SELECT `+maintenanceWindowColumns+` FROM cmp_kvm_host_maintenance_windows
		WHERE (tenant_id,project_id,site_id,host_id,maintenance_id)=($1,$2,$3,$4,$5)`,
		actor.Tenant, actor.Project, site, host, id))
}

func ensureNoActiveMaintenance(ctx context.Context, tx *sql.Tx, actor identity.Scope, host Host) error {
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_kvm_host_maintenance_windows
		WHERE (tenant_id,project_id,site_id,host_id)=($1,$2,$3,$4) AND finished_at IS NULL)`,
		actor.Tenant, actor.Project, host.Site, host.ID).Scan(&active)
	if err == nil && active {
		return ErrConflict
	}
	return err
}

func (s Store) GetHostMaintenanceWindow(ctx context.Context, token string, scope identity.Scope, site, host, id string) (HostMaintenanceWindow, error) {
	if !identifier.MatchString(host) || !identifier.MatchString(id) {
		return HostMaintenanceWindow{}, ErrInvalid
	}
	var result HostMaintenanceWindow
	err := s.inProject(ctx, token, scope, site, identity.View, true, func(tx *sql.Tx, actor identity.Scope, _ identity.Membership) error {
		var err error
		result, err = readMaintenanceWindow(ctx, tx, actor, site, host, id)
		return hiddenMissing(err)
	})
	return result, err
}

func (s Store) StartHostMaintenanceWindow(ctx context.Context, token string, scope identity.Scope, site, host, id string, revision int64) (HostMaintenanceWindow, error) {
	return s.changeMaintenanceWindow(ctx, token, scope, site, host, id, revision,
		func(tx *sql.Tx, actor identity.Scope, locked Host, previous HostMaintenanceWindow, exists bool) (HostMaintenanceWindow, error) {
			if exists {
				if previous.StartedBy == actor.Principal && previous.StartedRevision == revision {
					return previous, nil
				}
				return HostMaintenanceWindow{}, ErrConflict
			}
			state, err := checkMaintenanceReadiness(ctx, tx, actor, locked, revision)
			if err != nil {
				return HostMaintenanceWindow{}, err
			}
			if state.ActiveMaintenance != "" {
				return HostMaintenanceWindow{}, ErrConflict
			}
			if err := advanceMaintenanceRevision(ctx, tx, actor, locked); err != nil {
				return HostMaintenanceWindow{}, err
			}
			return scanMaintenanceWindow(tx.QueryRowContext(ctx, `INSERT INTO cmp_kvm_host_maintenance_windows
				(tenant_id,project_id,site_id,host_id,maintenance_id,started_by,started_revision,started_generation,start_empty_inventory_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING `+maintenanceWindowColumns,
				actor.Tenant, actor.Project, site, host, id, actor.Principal, revision, locked.Generation, state.EmptyInventoryAt))
		})
}

func (s Store) FinishHostMaintenanceWindow(ctx context.Context, token string, scope identity.Scope, site, host, id string, revision int64) (HostMaintenanceWindow, error) {
	return s.changeMaintenanceWindow(ctx, token, scope, site, host, id, revision,
		func(tx *sql.Tx, actor identity.Scope, locked Host, previous HostMaintenanceWindow, exists bool) (HostMaintenanceWindow, error) {
			if !exists {
				return HostMaintenanceWindow{}, identity.ErrForbidden
			}
			if previous.FinishedAt != nil {
				if *previous.FinishedBy == actor.Principal && *previous.FinishedRevision == revision {
					return previous, nil
				}
				return HostMaintenanceWindow{}, ErrConflict
			}
			state, err := checkMaintenanceReadiness(ctx, tx, actor, locked, revision)
			if err != nil {
				return HostMaintenanceWindow{}, err
			}
			if !state.EmptyInventoryAt.After(previous.StartedAt) {
				return HostMaintenanceWindow{}, ErrConflict
			}
			if err := advanceMaintenanceRevision(ctx, tx, actor, locked); err != nil {
				return HostMaintenanceWindow{}, err
			}
			return scanMaintenanceWindow(tx.QueryRowContext(ctx, `UPDATE cmp_kvm_host_maintenance_windows
				SET finished_by=$6,finished_at=clock_timestamp(),finished_revision=$7,finished_generation=$8,finish_empty_inventory_at=$9
				WHERE (tenant_id,project_id,site_id,host_id,maintenance_id)=($1,$2,$3,$4,$5) RETURNING `+maintenanceWindowColumns,
				actor.Tenant, actor.Project, site, host, id, actor.Principal, revision, locked.Generation, state.EmptyInventoryAt))
		})
}

func (s Store) changeMaintenanceWindow(ctx context.Context, token string, scope identity.Scope, site, host, id string, revision int64,
	change func(*sql.Tx, identity.Scope, Host, HostMaintenanceWindow, bool) (HostMaintenanceWindow, error)) (HostMaintenanceWindow, error) {
	if !identifier.MatchString(host) || !identifier.MatchString(id) || revision < 1 {
		return HostMaintenanceWindow{}, ErrInvalid
	}
	var result HostMaintenanceWindow
	err := s.inProject(ctx, token, scope, site, identity.Manage, false, func(tx *sql.Tx, actor identity.Scope, _ identity.Membership) error {
		locked, err := readHost(ctx, tx, actor, site, host, true)
		if err != nil {
			return err
		}
		previous, err := readMaintenanceWindow(ctx, tx, actor, site, host, id)
		exists := err == nil
		if !exists && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		result, err = change(tx, actor, locked, previous, exists)
		return err
	})
	return result, err
}

func advanceMaintenanceRevision(ctx context.Context, tx *sql.Tx, actor identity.Scope, host Host) error {
	_, err := tx.ExecContext(ctx, `UPDATE cmp_kvm_hosts SET revision=revision+1
		WHERE (tenant_id,project_id,site_id,host_id)=($1,$2,$3,$4)`, actor.Tenant, actor.Project, host.Site, host.ID)
	return err
}

func checkMaintenanceReadiness(ctx context.Context, tx *sql.Tx, actor identity.Scope, host Host, revision int64) (HostMaintenance, error) {
	if host.Revision != revision {
		return HostMaintenance{}, ErrStale
	}
	state, err := readHostMaintenance(ctx, tx, actor, host.Site, host.ID)
	if err == nil && !state.Ready {
		return HostMaintenance{}, ErrConflict
	}
	return state, err
}
