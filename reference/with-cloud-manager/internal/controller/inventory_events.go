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
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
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
	if !inventoryEventID.MatchString(event.ID) || !validDiscoverySchedule(event.Region, event.Kind) {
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
	ctx, cancel := context.WithTimeout(ctx, pgretry.QueryTimeout)
	defer cancel()
	var receipt InventoryEventReceipt
	err := pgretry.Retry(ctx, func(ctx context.Context) error {
		return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
			actor, binding, err := authorizeInventoryEvent(ctx, tx, token, scope, account)
			if err != nil {
				return err
			}
			event, err := resolve(binding)
			if err != nil {
				return err
			}
			receipt, err = submitInventoryEvent(ctx, tx, actor, account, event)
			return err
		})
	})
	if err != nil {
		return InventoryEventReceipt{}, err
	}
	return receipt, nil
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
	if err := requireInventoryEventMember(ctx, tx, actor); err != nil {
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
	var scheduleID int64
	err = tx.QueryRowContext(ctx, `SELECT schedule_id FROM cmp_inventory_schedules
		WHERE (tenant_id,account_id,region,kind,target_id)=($1,$2,$3,$4,'') AND enabled
		FOR UPDATE`, actor.Tenant, account, event.Region, event.Kind).Scan(&scheduleID)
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
	if _, err := tx.ExecContext(ctx, `UPDATE cmp_inventory_schedules AS plan
		SET next_at=CASE WHEN lease_until IS NULL AND failures=0 AND NOT event_refresh_pending
		                 THEN LEAST(next_at,statement_timestamp()) ELSE next_at END,
		    event_refresh_pending=event_refresh_pending OR lease_until IS NOT NULL OR EXISTS (
			    SELECT 1 FROM cmp_inventory_scopes AS scan
			    WHERE (scan.tenant_id,scan.account_id,scan.region,scan.kind)=(plan.tenant_id,plan.account_id,plan.region,plan.kind)
			      AND scan.running)
		WHERE plan.schedule_id=$1`, scheduleID); err != nil {
		return InventoryEventReceipt{}, err
	}
	return receipt, nil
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
	result, err := s.db.ExecContext(ctx, `WITH expired AS (
		SELECT ctid FROM cmp_inventory_event_receipts
		WHERE accepted_at<statement_timestamp()-interval '7 days'
		ORDER BY accepted_at LIMIT 1000 FOR UPDATE SKIP LOCKED
	)
	DELETE FROM cmp_inventory_event_receipts AS event USING expired WHERE event.ctid=expired.ctid`)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
