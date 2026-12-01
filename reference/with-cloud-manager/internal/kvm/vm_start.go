package kvm

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
)

func (s Store) RequestVMStart(ctx context.Context, token string, scope identity.Scope, site, id string, revision int64) (VM, error) {
	if !hostUUID.MatchString(id) || revision < 1 {
		return VM{}, ErrInvalid
	}
	var result vmRecord
	err := s.inProject(ctx, token, scope, site, identity.Execute, false, func(tx *sql.Tx, actor identity.Scope, member identity.Membership) error {
		v, err := readVM(ctx, tx, actor, site, id, true)
		if err != nil {
			return err
		}
		if v.Revision != revision {
			return ErrStale
		}
		if v.State != "stopped" {
			return ErrConflict
		}
		host, err := readHost(ctx, tx, actor, site, v.Host, false)
		if err != nil {
			return err
		}
		if host.Draining || host.FenceState != "" {
			return ErrConflict
		}
		var migrating bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_kvm_cold_migrations
			WHERE vm_id=$1::uuid AND status='pending')`, id).Scan(&migrating); err != nil {
			return err
		}
		if migrating {
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_kvm_vms SET state='start_requested',
			start_requester_id=$2,start_requester_revision=$3,revision=revision+1,
			updated_at=clock_timestamp() WHERE vm_id=$1::uuid`, id, actor.Principal, member.Revision); err != nil {
			return err
		}
		result, err = readVM(ctx, tx, actor, site, id, false)
		if err != nil {
			return err
		}
		return recordEvent(ctx, tx, actor, site, v.Host, "vm_start_request", v.Placement)
	})
	return result.VM, err
}

func reviewVMStart(ctx context.Context, tx *sql.Tx, actor identity.Scope, site string, v vmRecord, member identity.Membership, decision string) error {
	if v.startRequester == actor.Principal {
		return identity.ErrForbidden
	}
	event := "vm_start_reject"
	if decision == "approve" {
		if v.State != "start_requested" {
			return ErrConflict
		}
		if err := checkVMGrant(ctx, tx, actor, v.startRequester, "execute", v.startRequesterRevision); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_kvm_vms SET state='start_queued',start_reviewer_id=$2,
			start_reviewer_revision=$3,revision=revision+1,updated_at=clock_timestamp() WHERE vm_id=$1::uuid`,
			v.ID, actor.Principal, member.Revision); err != nil {
			return err
		}
		event = "vm_start_approve"
	} else if err := settleVMStart(ctx, tx, v.ID, "stopped", v.Observation); err != nil {
		return err
	}
	return recordEvent(ctx, tx, actor, site, v.Host, event, v.Placement)
}

func settleVMStart(ctx context.Context, tx *sql.Tx, id, state, evidence string) error {
	_, err := tx.ExecContext(ctx, `UPDATE cmp_kvm_vms SET state=$2,observation=$3,revision=revision+1,
		start_requester_id='',start_requester_revision=0,start_reviewer_id='',start_reviewer_revision=0,
		shutdown_requester_id=CASE WHEN $2='running' THEN '' ELSE shutdown_requester_id END,
		shutdown_requester_revision=CASE WHEN $2='running' THEN 0 ELSE shutdown_requester_revision END,
		shutdown_reviewer_id=CASE WHEN $2='running' THEN '' ELSE shutdown_reviewer_id END,
		shutdown_reviewer_revision=CASE WHEN $2='running' THEN 0 ELSE shutdown_reviewer_revision END,
		updated_at=clock_timestamp() WHERE vm_id=$1::uuid`, id, state, evidence)
	return err
}
