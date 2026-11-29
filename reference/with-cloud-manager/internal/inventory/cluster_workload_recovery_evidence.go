package inventory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

type WorkloadWatchSnapshotEvidence struct {
	ID, IdentitiesSHA256 string
	ObservedAt           time.Time
	ClusterVersion       ClusterVersionObservation
}

// ReadPublishedWorkloadWatch captures evidence from the publication transaction.
func ReadPublishedWorkloadWatch(ctx context.Context, tx *sql.Tx, key Key, id string, revision int64) (WorkloadWatchSnapshotEvidence, error) {
	var evidence WorkloadWatchSnapshotEvidence
	err := tx.QueryRowContext(ctx, `SELECT w.snapshot_id::text,w.observed_at,COALESCE(o.kubernetes_cluster->>'version',''),o.observed_at,(
		SELECT encode(sha256(convert_to(COALESCE(string_agg(
			concat_ws(E'\n',item.value->>'namespace',item.value->>'kind',item.value->>'name',item.value->>'uid') || E'\n',
			'' ORDER BY item.position),''),'UTF8')),'hex')
		FROM jsonb_array_elements(w.workloads) WITH ORDINALITY AS item(value,position)
	)
	FROM cmp_inventory_scopes AS s JOIN cmp_cluster_workloads AS w USING (scope_id)
	JOIN cmp_inventory_objects AS o ON (o.scope_id,o.external_id)=(w.scope_id,w.external_id)
	WHERE (s.tenant_id,s.account_id,s.region,s.kind,w.external_id,w.credential_revision)=($1,$2,$3,$4,$5,$6)
	  AND w.watch_snapshot_id=w.snapshot_id`, key.Tenant, key.Account, key.Region, key.Kind, id, revision).
		Scan(&evidence.ID, &evidence.ObservedAt, &evidence.ClusterVersion.Version, &evidence.ClusterVersion.ObservedAt, &evidence.IdentitiesSHA256)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkloadWatchSnapshotEvidence{}, ErrStale
	}
	return evidence, err
}

// WorkloadIdentitiesDigest uses the persisted order of validated, normalized workload identities.
func WorkloadIdentitiesDigest(items []provider.ClusterWorkload) string {
	var canonical strings.Builder
	for _, item := range items {
		for _, field := range [...]string{item.Namespace, item.Kind, item.Name, item.UID} {
			canonical.WriteString(field)
			canonical.WriteByte('\n')
		}
	}
	digest := sha256.Sum256([]byte(canonical.String()))
	return hex.EncodeToString(digest[:])
}
