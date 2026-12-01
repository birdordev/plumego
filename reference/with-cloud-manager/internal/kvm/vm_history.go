package kvm

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"time"

	"with-cloud-manager/internal/identity"
)

type VMHistoryEvent struct {
	Revision    int64     `json:"revision,string"`
	Host        string    `json:"host"`
	Placement   string    `json:"placement_id"`
	Actor       string    `json:"actor"`
	Action      string    `json:"action"`
	State       string    `json:"state"`
	Observation string    `json:"observation,omitempty"`
	OccurredAt  time.Time `json:"occurred_at"`
}

type VMHistory struct {
	VM               string           `json:"vm_id"`
	SnapshotRevision int64            `json:"snapshot_revision,string"`
	Events           []VMHistoryEvent `json:"events"`
	Next             string           `json:"next,omitempty"`
}

func recordVMEvent(ctx context.Context, tx *sql.Tx, actor identity.Scope, site, vm, action string) error {
	var event int64
	err := tx.QueryRowContext(ctx, `INSERT INTO cmp_kvm_events
		(tenant_id,project_id,site_id,host_id,actor_id,action,placement_id,vm_id,vm_revision,vm_state,vm_observation)
		SELECT p.tenant_id,p.project_id,p.site_id,p.host_id,$5,$6,p.placement_id,v.vm_id,v.revision,v.state,v.observation
		FROM cmp_kvm_vms AS v JOIN cmp_kvm_placements AS p USING (placement_id)
		WHERE (p.tenant_id,p.project_id,p.site_id,v.vm_id)=($1,$2,$3,$4::uuid)
		RETURNING event_id`, actor.Tenant, actor.Project, site, vm, actor.Principal, action).Scan(&event)
	return hiddenMissing(err)
}

func (s Store) ListVMHistory(ctx context.Context, token string, scope identity.Scope, site, id, after string, limit int) (VMHistory, error) {
	if !hostUUID.MatchString(id) || limit < 1 || limit > 100 {
		return VMHistory{}, ErrInvalid
	}
	var cursor [sha256.Size + 16]byte
	if after != "" {
		if len(after) != base64.RawURLEncoding.EncodedLen(len(cursor)) {
			return VMHistory{}, ErrInvalid
		}
		if n, err := base64.RawURLEncoding.Strict().Decode(cursor[:], []byte(after)); err != nil || n != len(cursor) {
			return VMHistory{}, ErrInvalid
		}
	}
	history := VMHistory{VM: id, Events: []VMHistoryEvent{}}
	err := s.inProject(ctx, token, scope, site, identity.View, true, func(tx *sql.Tx, actor identity.Scope, _ identity.Membership) error {
		var revision int64
		if err := tx.QueryRowContext(ctx, `SELECT v.revision FROM cmp_kvm_vms AS v JOIN cmp_kvm_placements AS p USING (placement_id)
			WHERE (p.tenant_id,p.project_id,p.site_id,v.vm_id)=($1,$2,$3,$4::uuid)`,
			actor.Tenant, actor.Project, site, id).Scan(&revision); err != nil {
			return hiddenMissing(err)
		}
		history.SnapshotRevision = revision
		upper := revision
		binding := sha256.Sum256([]byte(strings.Join([]string{"kvm-vm-history", actor.Tenant, actor.Project, site, id}, "\x00")))
		if after != "" {
			snapshot := int64(binary.BigEndian.Uint64(cursor[sha256.Size:]))
			before := int64(binary.BigEndian.Uint64(cursor[sha256.Size+8:]))
			if snapshot < 1 || before < 2 || before > snapshot {
				return ErrInvalid
			}
			if [sha256.Size]byte(cursor[:sha256.Size]) != binding || snapshot > revision {
				return ErrStale
			}
			history.SnapshotRevision, upper = snapshot, before-1
		}
		if err := history.readEvents(ctx, tx, actor, site, upper, limit+1); err != nil {
			return err
		}
		if len(history.Events) > limit {
			history.Events = history.Events[:limit]
			copy(cursor[:sha256.Size], binding[:])
			binary.BigEndian.PutUint64(cursor[sha256.Size:], uint64(history.SnapshotRevision))
			binary.BigEndian.PutUint64(cursor[sha256.Size+8:], uint64(history.Events[limit-1].Revision))
			history.Next = base64.RawURLEncoding.EncodeToString(cursor[:])
		}
		return nil
	})
	return history, err
}

func (h *VMHistory) readEvents(ctx context.Context, tx *sql.Tx, actor identity.Scope, site string, upper int64, limit int) error {
	rows, err := tx.QueryContext(ctx, `SELECT vm_revision,host_id,placement_id,actor_id,action,vm_state,vm_observation,occurred_at
		FROM cmp_kvm_events WHERE vm_id=$1::uuid AND vm_revision<=$2 AND (tenant_id,project_id,site_id)=($3,$4,$5)
		ORDER BY vm_revision DESC LIMIT $6`, h.VM, upper, actor.Tenant, actor.Project, site, limit)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var event VMHistoryEvent
		if err := rows.Scan(&event.Revision, &event.Host, &event.Placement, &event.Actor, &event.Action,
			&event.State, &event.Observation, &event.OccurredAt); err != nil {
			return err
		}
		h.Events = append(h.Events, event)
	}
	return rows.Err()
}
