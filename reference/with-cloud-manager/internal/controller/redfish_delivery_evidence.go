package controller

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider/redfish"
)

const RedfishDeliveryReceiptsMigration = "0334_redfish_delivery_receipts"
const RedfishDeliveryDigestMigration = "0335_redfish_delivery_digest"

var (
	ErrRedfishDeliveryMissing = errors.New("matching event receipt was not found")
	ErrRedfishDeliveryPending = errors.New("no qualifying scheduled scan has completed after event acceptance")
)

type RedfishDeliveryEvidence struct {
	Tenant             string    `json:"tenant"`
	Project            string    `json:"project"`
	Account            string    `json:"account"`
	Site               string    `json:"site"`
	Principal          string    `json:"principal"`
	ReceiptID          string    `json:"receipt_id"`
	DeliverySHA256     string    `json:"delivery_sha256,omitempty"`
	ScheduleID         int64     `json:"schedule_id,string"`
	CredentialRevision int64     `json:"credential_revision,string"`
	SourceRevision     int64     `json:"source_revision,string"`
	ReceiptFence       int64     `json:"receipt_fence,string"`
	ScanFence          int64     `json:"scan_fence,string"`
	ScanGeneration     int64     `json:"scan_generation,string"`
	AcceptedAt         time.Time `json:"accepted_at"`
	ScanStartedAt      time.Time `json:"scan_started_at"`
	ScanCompletedAt    time.Time `json:"scan_completed_at"`
}

func (s Store) RedfishEventDeliveryEvidence(ctx context.Context, target RedfishSubscriptionTarget, token,
	principal, eventID string) (RedfishDeliveryEvidence, error) {
	return s.redfishEventDeliveryEvidence(ctx, target, token, principal, func(remote string) (string, error) {
		return redfish.InventoryEventReceiptID(remote, eventID)
	})
}

func (s Store) RedfishEventDeliveryEvidenceByReceipt(ctx context.Context, target RedfishSubscriptionTarget, token,
	principal, receipt string) (RedfishDeliveryEvidence, error) {
	if !redfish.ValidInventoryEventReceiptID(receipt) {
		return RedfishDeliveryEvidence{}, identity.ErrAccountInvalid
	}
	return s.redfishEventDeliveryEvidence(ctx, target, token, principal, func(string) (string, error) { return receipt, nil })
}

func (s Store) redfishEventDeliveryEvidence(ctx context.Context, target RedfishSubscriptionTarget, token, principal string,
	resolveReceipt func(string) (string, error),
) (RedfishDeliveryEvidence, error) {
	if !eventPrincipalID.MatchString(principal) {
		return RedfishDeliveryEvidence{}, identity.ErrAccountInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	evidence := RedfishDeliveryEvidence{
		Tenant: target.Scope.Tenant, Project: target.Scope.Project, Account: target.Account, Site: target.Site, Principal: principal,
	}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if err := pgstandby.RequirePrimary(ctx, tx); err != nil {
			return err
		}
		binding, _, err := authorizeRedfishSubscription(ctx, tx, target, token, identity.Manage, false)
		if err != nil {
			return err
		}
		evidence.ReceiptID, err = resolveReceipt(binding.RemoteIdentity)
		if err != nil {
			return identity.ErrAccountInvalid
		}
		sourceScope := identity.Scope{Tenant: target.Scope.Tenant, Project: target.Scope.Project, Principal: principal}
		if err := requireInventoryEventMember(ctx, tx, sourceScope, false); err != nil {
			return err
		}
		source := InventoryEventSource{Principal: principal}
		found, err := readInventoryEventSource(ctx, tx, sourceScope, target.Account, &source, false)
		if err != nil {
			return err
		}
		if !found || !source.Active {
			return identity.ErrForbidden
		}
		evidence.CredentialRevision, evidence.SourceRevision = binding.Revision, source.Revision
		if err := readRedfishDeliveryReceipt(ctx, tx, &evidence); err != nil {
			return err
		}
		if evidence.ScanFence > 0 {
			return nil
		}
		return readRedfishDeliveryScan(ctx, tx, &evidence)
	})
	if err != nil {
		return RedfishDeliveryEvidence{}, err
	}
	return evidence, nil
}

func readRedfishDeliveryReceipt(ctx context.Context, tx *sql.Tx, e *RedfishDeliveryEvidence) error {
	var fence, credential, source sql.NullInt64
	var started, completed sql.NullTime
	var enabled bool
	err := tx.QueryRowContext(ctx, `SELECT r.schedule_id,r.accepted_at,r.redfish_receipt_fence,r.redfish_credential_revision,
			r.redfish_source_revision,COALESCE(r.redfish_delivery_sha256,''),s.enabled,
			COALESCE(r.redfish_scan_fence,0),COALESCE(r.redfish_scan_generation,0),r.redfish_scan_started_at,r.redfish_scan_completed_at
		FROM cmp_inventory_event_receipts AS r JOIN cmp_inventory_schedules AS s
		  ON (s.schedule_id,s.tenant_id,s.account_id,s.region,s.kind)=(r.schedule_id,r.tenant_id,r.account_id,r.region,r.kind)
		WHERE (r.tenant_id,r.project_id,r.account_id,r.principal_id,r.event_id,r.region)=($1,$2,$3,$4,$5,$6)
		  AND r.kind='bare-metal' AND s.target_id=''`,
		e.Tenant, e.Project, e.Account, e.Principal, e.ReceiptID, e.Site).
		Scan(&e.ScheduleID, &e.AcceptedAt, &fence, &credential, &source, &e.DeliverySHA256, &enabled,
			&e.ScanFence, &e.ScanGeneration, &started, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRedfishDeliveryMissing
	}
	if err != nil {
		return err
	}
	if !fence.Valid || !credential.Valid || !source.Valid || credential.Int64 != e.CredentialRevision || source.Int64 != e.SourceRevision {
		return identity.ErrAccountStale
	}
	if !enabled {
		return identity.ErrAccountConflict
	}
	e.ReceiptFence = fence.Int64
	e.ScanStartedAt, e.ScanCompletedAt = started.Time, completed.Time
	return nil
}

func readRedfishDeliveryScan(ctx context.Context, tx *sql.Tx, e *RedfishDeliveryEvidence) error {
	err := tx.QueryRowContext(ctx, `SELECT scan.schedule_fence,scan.generation,scan.started_at,scan.completed_at
		FROM cmp_redfish_scheduled_scan_evidence AS scan JOIN cmp_inventory_scopes AS scope USING(scope_id)
		WHERE (scope.tenant_id,scope.account_id,scope.region,scope.kind)=($1,$2,$3,'bare-metal')
		  AND scan.schedule_id=$4 AND scan.credential_revision=$5 AND scan.schedule_fence>$6 AND scan.started_at>=$7`,
		e.Tenant, e.Account, e.Site, e.ScheduleID, e.CredentialRevision, e.ReceiptFence, e.AcceptedAt).
		Scan(&e.ScanFence, &e.ScanGeneration, &e.ScanStartedAt, &e.ScanCompletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRedfishDeliveryPending
	}
	return err
}
