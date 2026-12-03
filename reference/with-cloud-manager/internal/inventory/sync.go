package inventory

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
)

func (s Store) ScanPage(ctx context.Context, claim Claim, adapter provider.Discovery) (Claim, bool, error) {
	scope, err := s.scope(ctx, claim)
	if err != nil {
		return Claim{}, false, err
	}
	page, err := adapter.Discover(ctx, scope, claim.cursor)
	if err == nil {
		err = validateObservationPage(scope, page, claim.cursor)
	}
	var next Claim
	var done bool
	if err == nil {
		next, done, err = s.advance(ctx, claim, page, false)
	}
	if errors.Is(err, provider.ErrInventoryCursorLoop) || provider.IsFailure(err, provider.ExpiredCursor) || provider.IsRemoteAuthorizationDenial(err) {
		// Once a definitive vendor result has arrived, invalidate the checkpoint still owned by
		// this claim within a bounded window even if the caller was cancelled.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, _, restartErr := s.advance(cleanup, claim, provider.Page{}, true)
		if restartErr == nil {
			s.reportScanOutcome(cleanup, claim, false, true, err)
		}
		return Claim{}, false, errors.Join(err, restartErr)
	}
	if err != nil || done {
		s.reportScanOutcome(ctx, claim, done, false, err)
	}
	return next, done, err
}

func validateObservationPage(scope provider.Scope, page provider.Page, cursor string) error {
	if err := page.Validate(cursor); err != nil {
		return err
	}
	kind := scope.Kind
	for _, object := range page.Objects {
		if (kind == provider.LoadBalancer) != (object.LoadBalancer != nil) ||
			(kind == provider.DatabaseInstance) != (object.Database != nil) ||
			(kind == provider.ObjectBucket) != (object.Bucket != nil) ||
			(kind == provider.CacheInstance) != (object.Cache != nil) ||
			(kind == provider.KubernetesCluster) != (object.Cluster != nil) ||
			(object.Volume != nil && kind != provider.Volume) || (object.InstanceType != "" && kind != provider.Instance) ||
			(object.BareMetal != nil && (kind != provider.BareMetal || scope.Provider != provider.Redfish)) ||
			(object.RemoteProject != "" && (kind != provider.Instance || !provider.ValidRemoteProject(scope.Provider, object.RemoteProject))) {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
	}
	switch kind {
	case provider.SecurityGroupRule, provider.Snapshot, provider.LoadBalancer, provider.DNSZone, provider.DatabaseInstance, provider.ObjectBucket, provider.CacheInstance, provider.KubernetesCluster:
	default:
		return nil
	}
	seen := make(map[string]struct{}, len(page.Objects))
	for _, object := range page.Objects {
		var valid bool
		switch kind {
		case provider.Snapshot:
			valid = object.ValidSnapshot()
		case provider.SecurityGroupRule:
			_, hasParent := provider.SecurityRuleParent(object)
			valid = hasParent && object.Tags == nil
		case provider.LoadBalancer, provider.DatabaseInstance, provider.ObjectBucket, provider.CacheInstance, provider.KubernetesCluster:
			valid = object.Status != ""
		case provider.DNSZone:
			zone := provider.DNSZoneRef{ID: object.ID, Name: object.Name}
			valid = zone.Valid() && object.Status != "" && object.Tags == nil && len(object.PublicAddresses) == 0 && len(object.Links) == 0
		}
		if _, duplicate := seen[object.ID]; duplicate || !valid {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
		seen[object.ID] = struct{}{}
	}
	return nil
}

const confirmationScope = `NOT s.running AND s.completed_credential_revision=s.credential_revision
	AND a.mode IN ('read_only','write_enabled') AND a.credential_revision=s.credential_revision`

const missingCandidate = ` FROM cmp_inventory_objects AS o
	JOIN cmp_inventory_scopes AS s USING (scope_id)
	JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
	WHERE s.tenant_id=$1 AND s.account_id=$2 AND s.region=$3 AND s.kind=$4 AND o.external_id=$5
	  AND o.missing_generation=s.generation AND o.removed_at IS NULL AND ` + confirmationScope

type missingConfirmation struct {
	object                               provider.Object
	scope                                provider.Scope
	id, writeID                          string
	scopeID, generation, fence, revision int64
	absent                               bool
}

// ConfirmMissing marks the asset removed only after the authorized point lookup confirms it is missing.
func (s Store) ConfirmMissing(ctx context.Context, key Key, id string, adapter provider.Observer) (bool, error) {
	return s.ConfirmMissingWithCredentialRevision(ctx, key, id, 0, adapter)
}

func (s Store) ConfirmMissingWithCredentialRevision(ctx context.Context, key Key, id string, expected int64, adapter provider.Observer) (bool, error) {
	if id == "" || len(id) > provider.MaxObjectIDSize || expected < 0 {
		return false, ErrStale
	}
	confirmation := missingConfirmation{id: id}
	scope := &confirmation.scope
	err := s.db.QueryRowContext(ctx, "SELECT a.provider,a.remote_identity,s.region,s.kind,s.scope_id,s.generation,s.fence,s.credential_revision"+missingCandidate,
		key.Tenant, key.Account, key.Region, key.Kind, id).
		Scan(&scope.Provider, &scope.RemoteIdentity, &scope.Region, &scope.Kind,
			&confirmation.scopeID, &confirmation.generation, &confirmation.fence, &confirmation.revision)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrStale
	}
	if err != nil {
		return false, err
	}
	if expected != 0 && expected != confirmation.revision {
		return false, ErrStale
	}
	object, err := adapter.Observe(ctx, *scope, id)
	confirmation.absent = provider.IsFailure(err, provider.Absent)
	if err != nil && !confirmation.absent {
		return false, err
	}
	if !confirmation.absent {
		if object.ID != id {
			return false, &provider.Failure{Kind: provider.InvalidResponse}
		}
		if err := validateObservationPage(*scope, provider.Page{Objects: []provider.Object{object}}, ""); err != nil {
			return false, err
		}
	}

	confirmation.object, confirmation.writeID = object, rand.Text()
	err = s.writeMissingConfirmation(ctx, confirmation, false)
	if pgretry.Retryable(err) {
		retry, cancel := context.WithTimeout(ctx, pgretry.QueryTimeout)
		defer cancel()
		err = pgretry.Retry(retry, func(ctx context.Context) error {
			return s.writeMissingConfirmation(ctx, confirmation, true)
		})
	}
	return err == nil && confirmation.absent, err
}

func (s Store) writeMissingConfirmation(ctx context.Context, confirmation missingConfirmation, retry bool) error {
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		var current int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM cmp_inventory_scopes s
			JOIN cmp_cloud_accounts a USING (tenant_id,account_id)
			WHERE (s.scope_id,s.generation,s.fence,s.credential_revision)=($1,$2,$3,$4) AND `+confirmationScope+
			" FOR UPDATE OF s FOR SHARE OF a",
			confirmation.scopeID, confirmation.generation, confirmation.fence, confirmation.revision).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		// 获取作用域锁后再读资产，以当前行核对候选状态或本次已提交的确认。
		var candidate, committed bool
		err = tx.QueryRowContext(ctx, `SELECT missing_generation IS NOT DISTINCT FROM $3::bigint AND removed_at IS NULL,
			COALESCE(last_missing_confirmation_id=$4 AND
				CASE WHEN $5 THEN removed_at IS NOT NULL AND missing_generation=$3
				ELSE removed_at IS NULL AND missing_generation IS NULL AND seen_generation=$3 END,false)
			FROM cmp_inventory_objects WHERE (scope_id,external_id)=($1,$2) FOR UPDATE`,
			confirmation.scopeID, confirmation.id, confirmation.generation, confirmation.writeID, confirmation.absent).
			Scan(&candidate, &committed)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		if retry && committed {
			return nil
		}
		if !candidate {
			return ErrStale
		}
		return saveMissingConfirmation(ctx, tx, confirmation)
	})
}

func saveMissingConfirmation(ctx context.Context, tx *sql.Tx, confirmation missingConfirmation) error {
	if confirmation.absent {
		_, err := tx.ExecContext(ctx, `UPDATE cmp_inventory_objects
			SET removed_at=statement_timestamp(),last_missing_confirmation_id=$3
			WHERE (scope_id,external_id)=($1,$2)`, confirmation.scopeID, confirmation.id, confirmation.writeID)
		return err
	}
	if err := upsert(ctx, tx, confirmation.scopeID, confirmation.generation, confirmation.scope.Kind, []provider.Object{confirmation.object}); err != nil {
		return err
	}
	var recorded int
	err := tx.QueryRowContext(ctx, `UPDATE cmp_inventory_objects SET last_missing_confirmation_id=$3
		WHERE (scope_id,external_id)=($1,$2) AND seen_generation=$4 AND missing_generation IS NULL AND removed_at IS NULL
		RETURNING 1`, confirmation.scopeID, confirmation.id, confirmation.writeID, confirmation.generation).Scan(&recorded)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStale
	}
	return err
}
