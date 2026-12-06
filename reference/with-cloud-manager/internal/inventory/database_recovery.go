package inventory

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func CheckDatabaseRecoveryPoint(ctx context.Context, tx *sql.Tx, target MutationTarget, spec provider.DatabaseRecovery, observed time.Time) error {
	var db provider.DatabaseDetails
	var snapshotTime *time.Time
	if !observed.IsZero() {
		snapshotTime = &observed
	}
	scope := provider.DatabaseRestoreInstanceWindow
	if target.Provider == provider.TencentCVM && spec.RecoveryEngine() == "sqlserver" && spec.DestinationID != "" {
		scope = provider.DatabaseRestoreSourceWindow
	}
	err := tx.QueryRowContext(ctx, `SELECT snapshot.product,snapshot.engine
		FROM cmp_database_restore_windows AS snapshot
		JOIN cmp_inventory_objects AS o USING (scope_id,external_id)
		JOIN cmp_inventory_scopes AS s USING (scope_id)
		WHERE (snapshot.scope_id,snapshot.external_id,snapshot.credential_revision)=($1,$2,$3)
		  AND ($4::timestamptz IS NULL OR snapshot.observed_at=$4)
		  AND s.credential_revision=snapshot.credential_revision AND snapshot.recovery_scope=$6
		  AND snapshot.product=o.database_instance->>'product' AND snapshot.engine=o.database_instance->>'engine'
		  AND ($6<>'source_instance' OR $5::timestamptz<=snapshot.observed_at)
		  AND EXISTS (SELECT 1 FROM jsonb_array_elements(snapshot.windows) AS recovery_range
		    WHERE $5::timestamptz BETWEEN (recovery_range->>'start_at')::timestamptz AND (recovery_range->>'end_at')::timestamptz)
		FOR SHARE OF snapshot`, target.ScopeID, spec.SourceID, target.CredentialRevision, snapshotTime, spec.RestoreTime, scope).Scan(&db.Product, &db.Engine)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (db.Engine != spec.RecoveryEngine() || !provider.SupportsDatabaseRecovery(target.Provider, db))) {
		return identity.ErrAccountStale
	}
	return err
}

func CheckDatabaseRecoveryBackup(ctx context.Context, tx *sql.Tx, target MutationTarget, spec provider.DatabaseRecovery, observed time.Time) error {
	var db provider.DatabaseDetails
	var snapshotTime *time.Time
	if !observed.IsZero() {
		snapshotTime = &observed
	}
	err := tx.QueryRowContext(ctx, `SELECT snapshot.product,snapshot.engine
		FROM cmp_database_backups AS snapshot
		JOIN cmp_inventory_objects AS o USING (scope_id,external_id)
		JOIN cmp_inventory_scopes AS s USING (scope_id)
		WHERE (snapshot.scope_id,snapshot.external_id,snapshot.credential_revision)=($1,$2,$3)
		  AND s.credential_revision=snapshot.credential_revision
		  AND ($4::timestamptz IS NULL OR snapshot.observed_at=$4)
		  AND snapshot.product=o.database_instance->>'product' AND snapshot.engine=o.database_instance->>'engine'
		  AND EXISTS (SELECT 1 FROM jsonb_array_elements(snapshot.backups) AS b
		    WHERE b->>'id'=$5 AND b->>'kind'='full' AND b->>'status'='ready'
		      AND CASE WHEN $6::boolean THEN b->>'format'='per_database' AND b->'file_recovery_eligible'='true'::jsonb
		        ELSE b->'recovery_eligible'='true'::jsonb END
		      AND ($7::text='' OR b->'replicas' @> jsonb_build_array(jsonb_build_object('region',$7::text,'status','ready')))
		      AND (b->>'started_at')::timestamptz >= statement_timestamp()-interval '30 days'
		      AND (b->>'ended_at')::timestamptz BETWEEN (b->>'started_at')::timestamptz AND statement_timestamp())
		FOR SHARE OF snapshot`, target.ScopeID, spec.SourceID, target.CredentialRevision, snapshotTime, spec.BackupID,
		spec.BackupFileID != "", spec.DestinationRegion).Scan(&db.Product, &db.Engine)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (db.Engine != spec.RecoveryEngine() || !provider.SupportsDatabaseRecovery(target.Provider, db))) {
		return identity.ErrAccountStale
	}
	return err
}

func CheckDatabaseRecoveryPlacement(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region string,
	source MutationTarget, spec provider.DatabaseRecovery, beforeWrite bool) ([3]int64, error) {
	return checkDatabaseRecoveryPlacement(ctx, tx, actor, account, region, source, spec, recoveryPlacementResolver(beforeWrite))
}

func ReadDatabaseRecoveryPlacement(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region string,
	source MutationTarget, spec provider.DatabaseRecovery) ([3]int64, error) {
	return checkDatabaseRecoveryPlacement(ctx, tx, actor, account, region, source, spec, readRecoveryNetwork)
}

type recoveryNetworkResolver func(context.Context, *sql.Tx, identity.Scope, string, string, string, provider.Kind) (MutationTarget, error)

func readRecoveryNetwork(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region, id string, kind provider.Kind) (MutationTarget, error) {
	return resolveMutation(ctx, tx, actor, account, region, id, kind, true, identity.View, false)
}

func recoveryPlacementResolver(beforeWrite bool) recoveryNetworkResolver {
	if beforeWrite {
		return ResolveNetworkMutation
	}
	return ResolveNetworkObservation
}

func checkDatabaseRecoveryPlacement(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region string,
	source MutationTarget, spec provider.DatabaseRecovery, resolve recoveryNetworkResolver) ([3]int64, error) {
	var revisions [3]int64
	var sourceVPC string
	var db provider.DatabaseDetails
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(o.links->0->>'id',''),o.database_instance->>'product',o.database_instance->>'engine'
		FROM cmp_inventory_objects AS o JOIN cmp_inventory_scopes AS s USING (scope_id)
		WHERE (o.scope_id,o.external_id,s.credential_revision)=($1,$2,$3)
		  AND o.links->0->>'kind'='network' AND o.database_instance IS NOT NULL`,
		source.ScopeID, spec.SourceID, source.CredentialRevision).Scan(&sourceVPC, &db.Product, &db.Engine)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (sourceVPC == "" || sourceVPC == spec.VPC || db.Engine != spec.RecoveryEngine() || !provider.SupportsDatabaseRecovery(source.Provider, db))) {
		return revisions, identity.ErrAccountStale
	}
	if err != nil {
		return revisions, err
	}
	return checkRecoveryPlacement(ctx, tx, actor, account, region, source, provider.CacheRecoveryPlacement{
		VPC: spec.VPC, Subnet: spec.Subnet, SecurityGroup: spec.SecurityGroup, Zone: spec.Zone,
	}, resolve)
}

func CheckCacheRecoveryPlacement(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region string,
	source MutationTarget, spec provider.CacheRecovery, beforeWrite bool) ([3]int64, error) {
	return checkCacheRecoveryPlacement(ctx, tx, actor, account, region, source, spec, recoveryPlacementResolver(beforeWrite))
}

func ReadCacheRecoveryPlacement(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region string,
	source MutationTarget, spec provider.CacheRecovery) ([3]int64, error) {
	return checkCacheRecoveryPlacement(ctx, tx, actor, account, region, source, spec, readRecoveryNetwork)
}

func checkCacheRecoveryPlacement(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region string,
	source MutationTarget, spec provider.CacheRecovery, resolve recoveryNetworkResolver) ([3]int64, error) {
	var valid bool
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(o.cache_instance->>'product'=$5 AND o.cache_instance->>'engine'='redis',false)
		AND EXISTS (SELECT 1 FROM jsonb_array_elements(o.links) AS link WHERE
			(link->>'kind',link->>'relation')=('network','in_network') AND link->>'id'<>$4)
		FROM cmp_inventory_objects AS o JOIN cmp_inventory_scopes AS s USING(scope_id)
		WHERE (o.scope_id,o.external_id,s.credential_revision)=($1,$2,$3)`, source.ScopeID, spec.SourceID, source.CredentialRevision, spec.VPC, provider.CacheRecoveryProduct(source.Provider)).Scan(&valid)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !valid) {
		return [3]int64{}, identity.ErrAccountStale
	}
	if err != nil {
		return [3]int64{}, err
	}
	return checkRecoveryPlacement(ctx, tx, actor, account, region, source, spec.CacheRecoveryPlacement, resolve)
}

func checkRecoveryPlacement(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region string,
	source MutationTarget, spec provider.CacheRecoveryPlacement, resolve recoveryNetworkResolver,
) ([3]int64, error) {
	var revisions [3]int64
	for i, dep := range []struct {
		kind provider.Kind
		id   string
	}{{provider.Network, spec.VPC}, {provider.Subnet, spec.Subnet}, {provider.SecurityGroup, spec.SecurityGroup}} {
		if dep.kind == provider.SecurityGroup && spec.SecurityGroup == "" {
			continue
		}
		target, err := resolve(ctx, tx, actor, account, region, dep.id, dep.kind)
		if err != nil {
			return revisions, err
		}
		var valid bool
		err = tx.QueryRowContext(ctx, `SELECT s.credential_revision=$3
			AND ($4<>'subnet' OR EXISTS (SELECT 1 FROM jsonb_array_elements(o.links) AS link
				WHERE (link->>'kind',link->>'relation',link->>'id')=('network','in_network',$5)))
			AND (NOT $6 OR $4<>'subnet' OR EXISTS (SELECT 1 FROM jsonb_array_elements(o.links) AS link
				WHERE (link->>'kind',link->>'relation',link->>'id')=('zone','in_zone',$7)))
			FROM cmp_inventory_objects AS o JOIN cmp_inventory_scopes AS s USING (scope_id)
			WHERE (o.scope_id,o.external_id)=($1,$2)`, target.ScopeID, dep.id, source.CredentialRevision,
			dep.kind, spec.VPC, source.Provider != provider.HuaweiECS, spec.Zone).Scan(&valid)
		if err != nil {
			return revisions, err
		}
		deleting, err := NetworkDeletionActive(ctx, tx, target.ScopeID, dep.id)
		if err != nil {
			return revisions, err
		}
		if !valid || deleting || target.CredentialRevision != source.CredentialRevision {
			return revisions, identity.ErrAccountStale
		}
		revisions[i] = target.OwnershipRevision
	}
	return revisions, nil
}
