package kvm

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"strings"

	"with-cloud-manager/internal/identity"
)

const fenceHistoryCursorSize = sha256.Size + 16

func (s Store) GetHostFence(ctx context.Context, token string, scope identity.Scope, site, id, after string, limit int) (HostFenceHistory, error) {
	if !identifier.MatchString(id) || limit < 1 || limit > 100 {
		return HostFenceHistory{}, ErrInvalid
	}
	var cursor [fenceHistoryCursorSize]byte
	if after != "" {
		if len(after) != base64.RawURLEncoding.EncodedLen(len(cursor)) {
			return HostFenceHistory{}, ErrInvalid
		}
		if n, err := base64.RawURLEncoding.Decode(cursor[:], []byte(after)); err != nil || n != len(cursor) {
			return HostFenceHistory{}, ErrInvalid
		}
	}
	history := HostFenceHistory{Events: []HostFenceEvent{}}
	err := s.inProject(ctx, token, scope, site, identity.View, true, func(tx *sql.Tx, actor identity.Scope, _ identity.Membership) error {
		host, err := readHost(ctx, tx, actor, site, id, false)
		if err != nil {
			return err
		}
		history.Host = host
		history.SnapshotRevision = host.Revision
		upper := host.Revision
		binding := sha256.Sum256([]byte(strings.Join([]string{actor.Tenant, actor.Project, site, id, host.UUID}, "\x00")))
		if after != "" {
			snapshot := int64(binary.BigEndian.Uint64(cursor[sha256.Size:]))
			before := int64(binary.BigEndian.Uint64(cursor[sha256.Size+8:]))
			if snapshot < 1 || before < 2 || before > snapshot {
				return ErrInvalid
			}
			if [sha256.Size]byte(cursor[:sha256.Size]) != binding || snapshot > host.Revision {
				return ErrStale
			}
			history.SnapshotRevision = snapshot
			upper = before - 1
		}
		rows, err := tx.QueryContext(ctx, `SELECT host_revision,host_generation,actor_id,action,evidence_sha256,replacement_agent,occurred_at
			FROM cmp_kvm_host_fence_events
			WHERE (tenant_id,project_id,site_id,host_id)=($1,$2,$3,$4) AND host_revision<=$5
			ORDER BY host_revision DESC LIMIT $6`, actor.Tenant, actor.Project, site, id, upper, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var event HostFenceEvent
			if err := rows.Scan(&event.Revision, &event.Generation, &event.Actor, &event.Action,
				&event.EvidenceSHA256, &event.ReplacementAgent, &event.OccurredAt); err != nil {
				return err
			}
			history.Events = append(history.Events, event)
		}
		if err := rows.Err(); err != nil {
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
