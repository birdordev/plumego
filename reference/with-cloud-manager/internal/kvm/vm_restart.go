package kvm

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
)

func (s Store) RequestVMRestart(ctx context.Context, token string, scope identity.Scope, site, id string, revision int64) (VM, error) {
	if !hostUUID.MatchString(id) || revision < 1 {
		return VM{}, ErrInvalid
	}
	var result vmRecord
	err := s.inProject(ctx, token, scope, site, identity.Execute, false, func(tx *sql.Tx, actor identity.Scope, member identity.Membership) error {
		host, v, err := lockVMAndHost(ctx, tx, actor, site, id)
		if err != nil {
			return err
		}
		if v.Revision != revision {
			return ErrStale
		}
		if v.State != "running" || host.Draining || host.FenceState != "" || v.Capacity.GPU != 0 {
			return ErrConflict
		}
		if err := ensureVMNotMigrating(ctx, tx, id); err != nil {
			return err
		}
		if err := checkVMGrant(ctx, tx, actor, actor.Principal, "execute", member.Revision); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_kvm_vms SET state='restart_requested',restart_generation=$4,
			shutdown_requester_id=$2,shutdown_requester_revision=$3,revision=revision+1,
			observation='',updated_at=clock_timestamp() WHERE vm_id=$1::uuid`, id, actor.Principal, member.Revision, host.Generation); err != nil {
			return err
		}
		result, err = readVM(ctx, tx, actor, site, id, false)
		if err != nil {
			return err
		}
		return recordVMEvent(ctx, tx, actor, site, id, "vm_restart_request")
	})
	return result.VM, err
}

func reviewVMRestart(ctx context.Context, tx *sql.Tx, actor identity.Scope, site string, v vmRecord, member identity.Membership, decision string) error {
	if v.shutdownRequester == actor.Principal {
		return identity.ErrForbidden
	}
	if decision == "approve" {
		if v.State != "restart_requested" {
			return ErrConflict
		}
		host, err := readHost(ctx, tx, actor, site, v.Host, false)
		if err != nil {
			return err
		}
		if host.Draining || host.FenceState != "" || v.restartGeneration != host.Generation {
			return ErrConflict
		}
		if err := checkVMGrant(ctx, tx, actor, v.shutdownRequester, "execute", v.shutdownRequesterRevision); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_kvm_vms SET state='restart_queued',shutdown_reviewer_id=$2,
			shutdown_reviewer_revision=$3,revision=revision+1,updated_at=clock_timestamp() WHERE vm_id=$1::uuid`,
			v.ID, actor.Principal, member.Revision); err != nil {
			return err
		}
		return recordVMEvent(ctx, tx, actor, site, v.ID, "vm_restart_approve")
	}
	if v.State == "restart_start_queued" || (v.State == "restart_queued" && v.Observation == "defined") {
		if err := finishVMRestartStopped(ctx, tx, v.ID, v.Observation); err != nil {
			return err
		}
	} else if err := settleVMStart(ctx, tx, v.ID, "running", v.Observation); err != nil {
		return err
	}
	return recordVMEvent(ctx, tx, actor, site, v.ID, "vm_restart_reject")
}

func finishVMRestartStopped(ctx context.Context, tx *sql.Tx, id, evidence string) error {
	_, err := tx.ExecContext(ctx, `UPDATE cmp_kvm_vms SET state='stopped',observation=$2,restart_generation=0,
		revision=revision+1,updated_at=clock_timestamp() WHERE vm_id=$1::uuid`, id, evidence)
	return err
}

func observeVMRestartShutdown(ctx context.Context, tx *sql.Tx, actor identity.Scope, host Host, v vmRecord) (string, error) {
	if !host.Draining && v.restartGeneration == host.Generation {
		err := checkRestartGrants(ctx, tx, actor, v)
		if err == nil {
			return "vm_restart_stopped", setVMObservation(ctx, tx, v.ID, "restart_start_queued", "defined")
		}
		if !errors.Is(err, identity.ErrForbidden) {
			return "", err
		}
	}
	return "vm_restart_stop_only", finishVMRestartStopped(ctx, tx, v.ID, "defined")
}

func checkRestartGrants(ctx context.Context, tx *sql.Tx, actor identity.Scope, v vmRecord) error {
	if err := checkVMGrant(ctx, tx, actor, v.shutdownRequester, "execute", v.shutdownRequesterRevision); err != nil {
		return err
	}
	return checkVMGrant(ctx, tx, actor, v.shutdownReviewer, "approve", v.shutdownReviewerRevision)
}
