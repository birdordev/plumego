package controller

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type RedfishInventoryEventReceipt struct {
	ScheduleID string `json:"schedule_id,omitempty"`
	Accepted   int    `json:"accepted"`
	Duplicates int    `json:"duplicates"`
	Ignored    int    `json:"ignored"`
}

func (s Store) SubmitRedfishInventoryEvents(ctx context.Context, token string, scope identity.Scope, account string,
	delivery redfish.EventDelivery) (RedfishInventoryEventReceipt, error) {
	var receipt RedfishInventoryEventReceipt
	err := s.withInventoryEventSource(ctx, token, scope, account, func(ctx context.Context, tx *sql.Tx, actor identity.Scope, binding scheduleAccountBinding) error {
		if binding.provider != provider.Redfish {
			return identity.ErrForbidden
		}
		events, err := delivery.InventoryEvents(binding.remoteIdentity)
		switch {
		case errors.Is(err, redfish.ErrInvalidEventDelivery):
			return identity.ErrAccountInvalid
		case errors.Is(err, redfish.ErrForeignEventDelivery):
			return identity.ErrForbidden
		case err != nil:
			return err
		}
		receipt, err = submitRedfishInventoryEvents(ctx, tx, actor, account, binding.credentialRevision, events, delivery)
		return err
	})
	if err != nil {
		return RedfishInventoryEventReceipt{}, err
	}
	return receipt, nil
}

func submitRedfishInventoryEvents(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string, credentialRevision int64,
	events redfish.InventoryEvents, delivery redfish.EventDelivery) (RedfishInventoryEventReceipt, error) {
	receipt := RedfishInventoryEventReceipt{Ignored: events.Ignored, Duplicates: events.Duplicates}
	if len(events.IDs) == 0 {
		return receipt, nil
	}
	previousSchedule, matches, err := priorRedfishInventoryEvents(ctx, tx, actor, account, events)
	if err != nil {
		return receipt, err
	}
	if matches == len(events.IDs) {
		receipt.ScheduleID = strconv.FormatInt(previousSchedule, 10)
		receipt.Duplicates += matches
		return receipt, nil
	}
	scheduleID, err := lockInventoryEventSchedule(ctx, tx, actor.Tenant, account, events.Site, provider.BareMetal)
	if errors.Is(err, sql.ErrNoRows) {
		previousSchedule, matches, err = priorRedfishInventoryEvents(ctx, tx, actor, account, events)
		if err == nil && matches == len(events.IDs) {
			receipt.ScheduleID = strconv.FormatInt(previousSchedule, 10)
			receipt.Duplicates += matches
			return receipt, nil
		}
		if err == nil {
			err = identity.ErrAccountConflict
		}
	}
	if err != nil {
		return receipt, err
	}
	if matches != 0 && previousSchedule != scheduleID {
		return receipt, identity.ErrAccountConflict
	}
	deliveryDigest, err := delivery.Digest()
	if err != nil {
		return receipt, identity.ErrAccountInvalid
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO cmp_inventory_event_receipts
		(tenant_id,project_id,account_id,principal_id,event_id,region,kind,schedule_id,
		 redfish_receipt_fence,redfish_credential_revision,redfish_source_revision,redfish_delivery_sha256)
		SELECT $1,$2,$3,$4,event_id,$6,$7,s.schedule_id,s.fence,$9,source.revision,$10
		FROM unnest($5::text[]) AS incoming(event_id) CROSS JOIN cmp_inventory_schedules AS s
		JOIN cmp_inventory_event_sources AS source USING (tenant_id,account_id)
		WHERE s.schedule_id=$8 AND (source.project_id,source.principal_id)=($2,$4)
		ON CONFLICT DO NOTHING`, actor.Tenant, actor.Project, account, actor.Principal, events.IDs, events.Site, provider.BareMetal,
		scheduleID, credentialRevision, deliveryDigest)
	if err != nil {
		return receipt, err
	}
	accepted, err := result.RowsAffected()
	if err != nil {
		return receipt, err
	}
	receipt.ScheduleID = strconv.FormatInt(scheduleID, 10)
	receipt.Accepted = int(accepted)
	receipt.Duplicates += len(events.IDs) - receipt.Accepted
	if receipt.Accepted != 0 {
		err = requestInventoryRefresh(ctx, tx, scheduleID)
	}
	return receipt, err
}

func priorRedfishInventoryEvents(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string,
	events redfish.InventoryEvents) (scheduleID int64, matches int, err error) {
	var total int
	err = tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE (region,kind)=($6,$7)),COALESCE(min(schedule_id),0)
		FROM cmp_inventory_event_receipts WHERE (tenant_id,project_id,account_id,principal_id)=($1,$2,$3,$4)
		AND event_id=ANY($5::text[])`, actor.Tenant, actor.Project, account, actor.Principal, events.IDs, events.Site, provider.BareMetal).
		Scan(&total, &matches, &scheduleID)
	if err == nil && total != matches {
		err = identity.ErrAccountConflict
	}
	return scheduleID, matches, err
}
