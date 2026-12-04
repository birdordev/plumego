package controller

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
	"with-cloud-manager/internal/provider/redfish"
)

const InventoryEventRefreshMigration = "0191_inventory_event_refresh"

var inventoryEventID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,191}$`)

type InventoryEvent struct {
	ID     string        `json:"id"`
	Region string        `json:"region"`
	Kind   provider.Kind `json:"kind"`
}

type InventoryEventReceipt struct {
	ScheduleID string    `json:"schedule_id"`
	AcceptedAt time.Time `json:"accepted_at"`
	Duplicate  bool      `json:"duplicate"`
}

func (s Store) SubmitInventoryEvent(ctx context.Context, token string, scope identity.Scope, account string,
	event InventoryEvent) (InventoryEventReceipt, error) {
	if !inventoryEventID.MatchString(event.ID) || strings.HasPrefix(event.ID, redfish.InventoryEventIDPrefix) ||
		!validDiscoverySchedule(event.Region, event.Kind) {
		return InventoryEventReceipt{}, identity.ErrAccountInvalid
	}
	return s.acceptInventoryEvent(ctx, token, scope, account, func(_ scheduleAccountBinding) (InventoryEvent, error) {
		return event, nil
	})
}

func (s Store) SubmitNativeInventoryEvent(ctx context.Context, token string, scope identity.Scope, account string,
	notice publiccloud.InventoryNotice) (InventoryEventReceipt, error) {
	return s.acceptInventoryEvent(ctx, token, scope, account, func(binding scheduleAccountBinding) (InventoryEvent, error) {
		id, err := notice.EventID(publiccloud.InventoryNoticeScope{Provider: binding.provider, RemoteIdentity: binding.remoteIdentity})
		switch {
		case errors.Is(err, publiccloud.ErrInvalidInventoryNotice):
			return InventoryEvent{}, identity.ErrAccountInvalid
		case errors.Is(err, publiccloud.ErrForeignInventoryNotice):
			return InventoryEvent{}, identity.ErrForbidden
		case err != nil:
			return InventoryEvent{}, err
		}
		return InventoryEvent{ID: id, Region: notice.Region, Kind: provider.Instance}, nil
	})
}

func (s Store) acceptInventoryEvent(ctx context.Context, token string, scope identity.Scope, account string,
	resolve func(scheduleAccountBinding) (InventoryEvent, error)) (InventoryEventReceipt, error) {
	var receipt InventoryEventReceipt
	err := s.withInventoryEventSource(ctx, token, scope, account, func(ctx context.Context, tx *sql.Tx, actor identity.Scope, binding scheduleAccountBinding) error {
		event, err := resolve(binding)
		if err != nil {
			return err
		}
		receipt, err = submitInventoryEvent(ctx, tx, actor, account, event)
		return err
	})
	if err != nil {
		return InventoryEventReceipt{}, err
	}
	return receipt, nil
}

func (s Store) withInventoryEventSource(ctx context.Context, token string, scope identity.Scope, account string,
	work func(context.Context, *sql.Tx, identity.Scope, scheduleAccountBinding) error) error {
	ctx, cancel := context.WithTimeout(ctx, pgretry.QueryTimeout)
	defer cancel()
	return pgretry.Retry(ctx, func(ctx context.Context) error {
		return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
			actor, binding, err := authorizeInventoryEvent(ctx, tx, token, scope, account)
			if err != nil {
				return err
			}
			return work(ctx, tx, actor, binding)
		})
	})
}

func authorizeInventoryEvent(ctx context.Context, tx *sql.Tx, token string, scope identity.Scope, account string) (identity.Scope, scheduleAccountBinding, error) {
	actor, err := identity.NewStore(tx).AuthenticateService(ctx, token)
	if err != nil {
		return identity.Scope{}, scheduleAccountBinding{}, err
	}
	if actor.Tenant != scope.Tenant {
		return identity.Scope{}, scheduleAccountBinding{}, identity.ErrForbidden
	}
	actor.Project = scope.Project
	binding, err := readScheduleAccount(ctx, tx, actor, account, true)
	if err != nil {
		return identity.Scope{}, scheduleAccountBinding{}, err
	}
	if err := requireInventoryEventMember(ctx, tx, actor, true); err != nil {
		return identity.Scope{}, scheduleAccountBinding{}, err
	}
	source := InventoryEventSource{Principal: actor.Principal}
	found, err := readInventoryEventSource(ctx, tx, actor, account, &source, true)
	if err != nil {
		return identity.Scope{}, scheduleAccountBinding{}, err
	}
	if !found || !source.Active {
		return identity.Scope{}, scheduleAccountBinding{}, identity.ErrForbidden
	}
	if !binding.readable() {
		return identity.Scope{}, scheduleAccountBinding{}, identity.ErrAccountConflict
	}
	return actor, binding, nil
}

func submitInventoryEvent(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string, event InventoryEvent) (InventoryEventReceipt, error) {
	receipt, err := priorInventoryEvent(ctx, tx, actor, account, event)
	if !errors.Is(err, sql.ErrNoRows) {
		return receipt, err
	}
	scheduleID, err := lockInventoryEventSchedule(ctx, tx, actor.Tenant, account, event.Region, event.Kind)
	if errors.Is(err, sql.ErrNoRows) {
		// The plan may be deactivated while waiting for the lock; an event that already committed still returns its original receipt.
		if receipt, err := priorInventoryEvent(ctx, tx, actor, account, event); !errors.Is(err, sql.ErrNoRows) {
			return receipt, err
		}
		return InventoryEventReceipt{}, identity.ErrAccountConflict
	}
	if err != nil {
		return InventoryEventReceipt{}, err
	}
	receipt = InventoryEventReceipt{ScheduleID: strconv.FormatInt(scheduleID, 10)}
	err = tx.QueryRowContext(ctx, `INSERT INTO cmp_inventory_event_receipts
		(tenant_id,project_id,account_id,principal_id,event_id,region,kind,schedule_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING RETURNING accepted_at`,
		actor.Tenant, actor.Project, account, actor.Principal, event.ID, event.Region, event.Kind, scheduleID).Scan(&receipt.AcceptedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return priorInventoryEvent(ctx, tx, actor, account, event)
	}
	if err != nil {
		return InventoryEventReceipt{}, err
	}
	if err := requestInventoryRefresh(ctx, tx, scheduleID); err != nil {
		return InventoryEventReceipt{}, err
	}
	return receipt, nil
}

func lockInventoryEventSchedule(ctx context.Context, tx *sql.Tx, tenant, account, region string, kind provider.Kind) (int64, error) {
	var scheduleID int64
	err := tx.QueryRowContext(ctx, `SELECT schedule_id FROM cmp_inventory_schedules
		WHERE (tenant_id,account_id,region,kind,target_id)=($1,$2,$3,$4,'') AND enabled
		FOR UPDATE`, tenant, account, region, kind).Scan(&scheduleID)
	return scheduleID, err
}

func requestInventoryRefresh(ctx context.Context, tx *sql.Tx, scheduleID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE cmp_inventory_schedules AS plan
		SET next_at=CASE WHEN lease_until IS NULL AND failures=0 AND NOT event_refresh_pending
		                 THEN LEAST(next_at,statement_timestamp()) ELSE next_at END,
		    event_refresh_pending=event_refresh_pending OR lease_until IS NOT NULL OR EXISTS (
			    SELECT 1 FROM cmp_inventory_scopes AS scan
			    WHERE (scan.tenant_id,scan.account_id,scan.region,scan.kind)=(plan.tenant_id,plan.account_id,plan.region,plan.kind)
			      AND scan.running)
		WHERE plan.schedule_id=$1`, scheduleID)
	return err
}

func priorInventoryEvent(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string, event InventoryEvent) (InventoryEventReceipt, error) {
	var receipt InventoryEventReceipt
	var region, kind string
	err := tx.QueryRowContext(ctx, `SELECT schedule_id::text,accepted_at,region,kind FROM cmp_inventory_event_receipts
		WHERE (tenant_id,project_id,account_id,principal_id,event_id)=($1,$2,$3,$4,$5)`,
		actor.Tenant, actor.Project, account, actor.Principal, event.ID).
		Scan(&receipt.ScheduleID, &receipt.AcceptedAt, &region, &kind)
	if err != nil {
		return InventoryEventReceipt{}, err
	}
	if region != event.Region || kind != string(event.Kind) {
		return InventoryEventReceipt{}, identity.ErrAccountConflict
	}
	receipt.Duplicate = true
	return receipt, nil
}

func (s Store) PurgeExpiredInventoryEvents(ctx context.Context) (int64, error) {
	var removed int64
	err := s.db.QueryRowContext(ctx, `WITH expired AS (
		SELECT ctid FROM cmp_inventory_event_receipts
		WHERE accepted_at<statement_timestamp()-interval '7 days'
		ORDER BY accepted_at LIMIT 1000 FOR UPDATE SKIP LOCKED
	), receipts AS (
		DELETE FROM cmp_inventory_event_receipts AS event USING expired WHERE event.ctid=expired.ctid RETURNING 1
	), expired_jobs AS (
		SELECT ctid FROM cmp_kubernetes_job_failure_observations WHERE expires_at<=statement_timestamp()
		ORDER BY expires_at LIMIT 1000 FOR UPDATE SKIP LOCKED
	), failures AS (
		DELETE FROM cmp_kubernetes_job_failure_observations AS failure USING expired_jobs WHERE failure.ctid=expired_jobs.ctid RETURNING 1
	)
	SELECT (SELECT count(*) FROM receipts)+(SELECT count(*) FROM failures)`).Scan(&removed)
	return removed, err
}
