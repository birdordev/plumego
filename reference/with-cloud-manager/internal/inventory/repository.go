package inventory

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
)

var ErrUnavailable = errors.New("inventory scope unavailable")
var ErrStale = errors.New("inventory observation is no longer current")

type Key struct {
	Tenant  string
	Account string
	Region  string
	Kind    provider.Kind
}

type Claim struct {
	id         int64
	fence      int64
	generation int64
	cursor     string
	schedule   ScheduleLease
	key        Key
}

type Store struct {
	db          *sql.DB
	observeScan func(ScanObservation)
}

func NewStore(db *sql.DB) Store {
	return Store{db: db}
}

const InventoryCompletionMigration = "0134_inventory_completion"
const InventoryRepeatCompletionMigration = "0198_inventory_repeat_completion"
const InventoryRepeatWindowMigration = "0223_inventory_repeat_window"
const InventoryPageWriteIDMigration = "0238_inventory_page_write_id"
const CMDBVisibilityRevisionMigration = "0199_cmdb_visibility_revision"
const BareMetalScanProofMigration = "0220_bare_metal_scan_proof"

const VolumeInventoryMigration = "0156_volume_inventory_details"

const InstanceTypeInventoryMigration = "0160_instance_type_inventory"

const BareMetalInventoryMigration = "0329_bare_metal_inventory_details"

func Migrate(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, "0002_inventory"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0005_inventory_history"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0006_inventory_topology"); err != nil {
		return err
	}
	if err := MigrateOwnership(ctx, db); err != nil {
		return err
	}
	if err := migrateTagAssignment(ctx, db); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0015_confirmed_instance_deletions"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0035_inventory_public_addresses"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0040_snapshot_inventory"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0048_instance_image_reservations"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0050_image_copy_reservations"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0054_network_deletion_reservations"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0056_load_balancer_inventory"); err != nil {
		return err
	}
	if err := migrateLoadBalancerConfiguration(ctx, db); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0067_dns_zone_records"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0069_load_balancer_change_reservations"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0071_dns_zone_mutation"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0076_database_inventory"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0078_object_bucket_inventory"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0080_cache_inventory"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0082_kubernetes_inventory"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0084_cluster_node_pools"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0086_cluster_workloads"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0088_cluster_workload_checkpoints"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0090_workload_change_reservations"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0097_tag_observations"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0103_database_rename_reservations"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0106_instance_retirement_reservations"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0108_cache_rename_reservations"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, InventoryCompletionMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, BucketVersioningMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, BucketEncryptionMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, VolumeInventoryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, InstanceTypeInventoryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, BareMetalInventoryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, InstanceDesiredPowerMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RemoteProjectBindingsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, InventoryRepeatCompletionMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, CMDBVisibilityRevisionMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, InstanceSearchTermsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0202_inventory_instance_search_binding"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, BareMetalScanProofMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RedfishScheduledScanEvidenceMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, InventoryRepeatWindowMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, InventoryPageWriteIDMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0239_inventory_missing_confirmation"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, InstancePowerManagementMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, InstanceManagementCoverageMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AssetManagementMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AssetManagementTakeoverMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, PendingTakeoverQueueMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, TakeoverHistoryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, TakeoverConstraintMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0327_bare_metal_offline_interruption"); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, IdleResourceEvidenceMigration)
}

func (s Store) Claim(ctx context.Context, key Key, lease time.Duration) (Claim, error) {
	return s.ClaimWithCredentialRevision(ctx, key, lease, 0)
}

func (s Store) ClaimWithCredentialRevision(ctx context.Context, key Key, lease time.Duration, revision int64) (Claim, error) {
	claim, _, err := claimScope(ctx, s.db, key, lease, revision)
	return claim, err
}

type scopeQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func claimScope(ctx context.Context, db scopeQuerier, key Key, lease time.Duration, revision int64) (Claim, time.Time, error) {
	if revision < 0 || lease < time.Millisecond || lease > 15*time.Minute || !key.Kind.Valid() ||
		(key.Kind == provider.DNSZone && key.Region != provider.DNSGlobalScope) ||
		(key.Kind == provider.ObjectBucket && key.Region != provider.ObjectBucketGlobalScope) {
		return Claim{}, time.Time{}, ErrUnavailable
	}
	var claim Claim
	var expiry time.Time
	err := db.QueryRowContext(ctx, `
		WITH account AS (
			SELECT tenant_id,account_id,credential_revision FROM cmp_cloud_accounts
			WHERE tenant_id=$1 AND account_id=$2 AND mode IN ('read_only','write_enabled') AND ($6::bigint=0 OR credential_revision=$6) FOR SHARE
		)
		INSERT INTO cmp_inventory_scopes AS scope (tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,account_id,$3,$4,credential_revision,statement_timestamp()+$5*interval '1 millisecond'
		FROM account
		ON CONFLICT (tenant_id,account_id,region,kind) DO UPDATE SET
			fence=scope.fence+1, running=true, lease_until=EXCLUDED.lease_until,
			credential_revision=EXCLUDED.credential_revision,
			last_page_write_id=NULL,
			generation=CASE WHEN scope.running AND scope.credential_revision=EXCLUDED.credential_revision
				THEN scope.generation ELSE scope.generation+1 END,
			cursor=CASE WHEN scope.running AND scope.credential_revision=EXCLUDED.credential_revision
				THEN scope.cursor ELSE '' END,
			pages=CASE WHEN scope.running AND scope.credential_revision=EXCLUDED.credential_revision
				THEN scope.pages ELSE 0 END
		WHERE NOT scope.running OR scope.lease_until<=statement_timestamp()
			OR scope.credential_revision<>EXCLUDED.credential_revision
		RETURNING scope_id,fence,generation,cursor,lease_until`,
		key.Tenant, key.Account, key.Region, key.Kind, lease.Milliseconds(), revision).
		Scan(&claim.id, &claim.fence, &claim.generation, &claim.cursor, &expiry)
	if errors.Is(err, sql.ErrNoRows) {
		return Claim{}, time.Time{}, ErrUnavailable
	}
	return claim, expiry, err
}

const currentScope = ` FROM cmp_inventory_scopes AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
	WHERE s.scope_id=$1 AND s.fence=$2 AND s.generation=$3 AND s.lease_until>clock_timestamp()
	  AND a.mode IN ('read_only','write_enabled') AND a.credential_revision=s.credential_revision`

const active = currentScope + " AND s.running AND s.cursor=$4"

func (s Store) scope(ctx context.Context, claim Claim) (provider.Scope, error) {
	if claim.schedule.ID != 0 {
		if _, err := lockScheduleLease(ctx, s.db, claim); err != nil {
			return provider.Scope{}, err
		}
	}
	var scope provider.Scope
	err := s.db.QueryRowContext(ctx, "SELECT a.provider,a.remote_identity,s.region,s.kind"+active,
		claim.id, claim.fence, claim.generation, claim.cursor).
		Scan(&scope.Provider, &scope.RemoteIdentity, &scope.Region, &scope.Kind)
	if errors.Is(err, sql.ErrNoRows) {
		return provider.Scope{}, ErrStale
	}
	return scope, err
}

func (s Store) advance(ctx context.Context, claim Claim, page provider.Page, restart bool) (Claim, bool, error) {
	writeID := rand.Text()
	err := s.writePage(ctx, claim, page, restart, writeID, false)
	if pgretry.Retryable(err) {
		retry, cancel := context.WithTimeout(ctx, pgretry.QueryTimeout)
		defer cancel()
		err = pgretry.Retry(retry, func(ctx context.Context) error {
			return s.writePage(ctx, claim, page, restart, writeID, true)
		})
	}
	if err != nil {
		return Claim{}, false, err
	}
	claim.cursor = page.Next
	return claim, page.Next == "", nil
}

func (s Store) writePage(ctx context.Context, claim Claim, page provider.Page, restart bool, writeID string, retry bool) error {
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		var scopeID int64
		var pages int
		var committed bool
		var kind provider.Kind
		var scopeExpiry, scheduleExpiry time.Time
		err := tx.QueryRowContext(ctx, `WITH locked AS MATERIALIZED (
			SELECT s.scope_id,s.pages,s.kind,s.lease_until,COALESCE(s.last_page_write_id=$5,false) AS committed`+currentScope+`
			AND ((s.running AND s.cursor=$4) OR
			     ($6 AND s.last_page_write_id=$5 AND s.cursor=$7 AND s.running=($7<>'')))
			FOR UPDATE OF s FOR SHARE OF a)
			SELECT scope_id,pages,kind,lease_until,committed FROM locked WHERE lease_until>clock_timestamp()`,
			claim.id, claim.fence, claim.generation, claim.cursor, writeID, retry, page.Next).
			Scan(&scopeID, &pages, &kind, &scopeExpiry, &committed)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		if claim.schedule.ID != 0 {
			scheduleExpiry, err = lockScheduleLease(ctx, tx, claim)
			if err != nil {
				return err
			}
		}
		if committed {
			return requireScanLease(ctx, tx, scopeExpiry, scheduleExpiry)
		}
		if claim.cursor == "" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM cmp_inventory_cursors WHERE scope_id=$1", scopeID); err != nil {
				return err
			}
		}
		if page.Next != "" {
			if pages >= 9999 {
				return &provider.Failure{Kind: provider.InvalidResponse}
			}
			hash := sha256.Sum256([]byte(page.Next))
			result, err := tx.ExecContext(ctx, `INSERT INTO cmp_inventory_cursors(scope_id,fingerprint)
			VALUES ($1,$2) ON CONFLICT DO NOTHING`, scopeID, hash[:])
			if err != nil {
				return err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if count == 0 {
				return provider.ErrInventoryCursorLoop
			}
		}
		if len(page.Objects) != 0 {
			if err := upsert(ctx, tx, scopeID, claim.generation, kind, page.Objects); err != nil {
				return err
			}
		}
		switch {
		case restart:
			_, err = tx.ExecContext(ctx, "UPDATE cmp_inventory_scopes SET running=false,cursor='',last_page_write_id=$2 WHERE scope_id=$1", scopeID, writeID)
		case page.Next != "":
			_, err = tx.ExecContext(ctx, "UPDATE cmp_inventory_scopes SET cursor=$2,pages=pages+1,last_page_write_id=$3 WHERE scope_id=$1", scopeID, page.Next, writeID)
		default:
			err = complete(ctx, tx, scopeID, claim.generation, writeID, kind)
			if err == nil && kind == provider.BareMetal && claim.schedule.ID != 0 {
				err = recordRedfishScheduledScan(ctx, tx, scopeID, claim.schedule)
			}
		}
		if err != nil {
			return err
		}
		return requireScanLease(ctx, tx, scopeExpiry, scheduleExpiry)
	})
}

func requireScanLease(ctx context.Context, tx *sql.Tx, scopeExpiry, scheduleExpiry time.Time) error {
	if !scheduleExpiry.IsZero() && scheduleExpiry.Before(scopeExpiry) {
		scopeExpiry = scheduleExpiry
	}
	var valid bool
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp() < $1`, scopeExpiry).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return ErrStale
	}
	return nil
}

func upsert(ctx context.Context, tx *sql.Tx, id, generation int64, kind provider.Kind, objects []provider.Object) error {
	data, err := json.Marshal(objects)
	if err != nil {
		return err
	}
	if kind == provider.SecurityGroupRule {
		if err := lockSecurityRuleParents(ctx, tx, id, string(data)); err != nil {
			return err
		}
	}
	if kind == provider.Snapshot {
		if err := verifySnapshotOrigins(ctx, tx, id, string(data)); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_inventory_objects AS existing
		(scope_id,external_id,name,status,seen_generation,links,public_addresses,snapshot,load_balancer,database_instance,object_bucket,cache_instance,kubernetes_cluster,volume_details,bare_metal_details,instance_type,tag_keys,tag_observed_at,tag_credential_revision,idle_candidate_at)
		SELECT $1, "ID", "Name", "Status", $2, COALESCE(links,'[]'::jsonb), COALESCE(public_addresses,'[]'::jsonb), snapshot, load_balancer, database_instance, object_bucket, cache_instance, kubernetes_cluster, volume, bare_metal, COALESCE(instance_type,''),
			CASE WHEN jsonb_typeof(tags)='object' THEN ARRAY(
				SELECT tag.key FROM jsonb_each_text(tags) AS tag WHERE tag.value !~ '^[[:space:]]*$' ORDER BY tag.key
			) END,
			CASE WHEN jsonb_typeof(tags)='object' THEN statement_timestamp() END,
			CASE WHEN jsonb_typeof(tags)='object' THEN (SELECT credential_revision FROM cmp_inventory_scopes WHERE scope_id=$1) END,
			CASE WHEN $4 IN ('volume','elastic-ip') AND idle_candidate THEN statement_timestamp() END
		FROM (
			SELECT DISTINCT ON ("ID") "ID", "Name", "Status", links, public_addresses, snapshot, load_balancer, database_instance, object_bucket, cache_instance, kubernetes_cluster, volume, bare_metal, instance_type, tags, idle_candidate
			FROM ROWS FROM(jsonb_to_recordset($3::jsonb) AS ("ID" text, "Name" text, "Status" text, links jsonb, public_addresses jsonb, snapshot jsonb, load_balancer jsonb, database_instance jsonb, object_bucket jsonb, cache_instance jsonb, kubernetes_cluster jsonb, volume jsonb, bare_metal jsonb, instance_type text, tags jsonb, idle_candidate boolean))
				WITH ORDINALITY AS records
			ORDER BY "ID", ordinality DESC
		) AS deduplicated
		WHERE $4<>'security-group-rule' OR NOT EXISTS (
			SELECT 1 FROM cmp_inventory_scopes AS rule_scope
			JOIN cmp_inventory_scopes AS group_scope USING (tenant_id,account_id,region)
			JOIN cmp_inventory_objects AS parent ON parent.scope_id=group_scope.scope_id
			WHERE rule_scope.scope_id=$1 AND group_scope.kind='security-group'
			  AND parent.external_id=deduplicated.links->0->>'id' AND parent.deletion_confirmed_at IS NOT NULL
		)
		ON CONFLICT (scope_id,external_id) DO UPDATE SET
			name=EXCLUDED.name,status=EXCLUDED.status,seen_generation=EXCLUDED.seen_generation,
			bare_metal_offline_interrupted_at=CASE WHEN $4='bare-metal' AND EXCLUDED.status<>'off'
				THEN clock_timestamp() ELSE existing.bare_metal_offline_interrupted_at END,
			observed_at=EXCLUDED.observed_at,power_observation_source=EXCLUDED.power_observation_source,links=EXCLUDED.links ||
				CASE WHEN $4='volume' AND NOT EXISTS (
					SELECT 1 FROM jsonb_array_elements(EXCLUDED.links) AS link WHERE link->>'relation'='restored_from'
				) THEN COALESCE((SELECT jsonb_agg(link) FROM jsonb_array_elements(existing.links) AS link
					WHERE link->>'kind'='snapshot' AND link->>'relation'='restored_from'),'[]'::jsonb)
				ELSE '[]'::jsonb END ||
				CASE WHEN $4='image' AND NOT EXISTS (
					SELECT 1 FROM jsonb_array_elements(EXCLUDED.links) AS link WHERE link->>'relation'='created_from'
				) THEN COALESCE((SELECT jsonb_agg(link) FROM jsonb_array_elements(existing.links) AS link
					WHERE link->>'kind'='instance' AND link->>'relation'='created_from'),'[]'::jsonb)
				ELSE '[]'::jsonb END,public_addresses=EXCLUDED.public_addresses,
			missing_generation=NULL,removed_at=NULL,snapshot=EXCLUDED.snapshot,load_balancer=EXCLUDED.load_balancer,database_instance=EXCLUDED.database_instance,object_bucket=EXCLUDED.object_bucket,cache_instance=EXCLUDED.cache_instance,kubernetes_cluster=EXCLUDED.kubernetes_cluster,
			volume_details=EXCLUDED.volume_details,bare_metal_details=EXCLUDED.bare_metal_details,instance_type=EXCLUDED.instance_type,tag_keys=EXCLUDED.tag_keys,tag_observed_at=EXCLUDED.tag_observed_at,tag_credential_revision=EXCLUDED.tag_credential_revision,
			idle_candidate_at=EXCLUDED.idle_candidate_at
	WHERE existing.deletion_confirmed_at IS NULL`, id, generation, string(data), kind)
	if err != nil {
		return err
	}
	if kind != provider.Instance && !slices.ContainsFunc(objects, func(o provider.Object) bool { return o.Tags != nil }) {
		return nil
	}
	return assignProjects(ctx, tx, id, string(data))
}

// Use the same lock ordering as parent-group deletion, waiting for the deletion to commit before deciding whether a late page may be written.
func lockSecurityRuleParents(ctx context.Context, tx *sql.Tx, scopeID int64, data string) error {
	_, err := tx.ExecContext(ctx, `SELECT parent.external_id FROM cmp_inventory_scopes AS rule_scope
		JOIN cmp_inventory_scopes AS group_scope USING (tenant_id,account_id,region)
		JOIN cmp_inventory_objects AS parent ON parent.scope_id=group_scope.scope_id
		WHERE rule_scope.scope_id=$1 AND group_scope.kind='security-group'
		  AND parent.external_id IN (SELECT links->0->>'id' FROM jsonb_to_recordset($2::jsonb) AS incoming(links jsonb))
		ORDER BY group_scope.scope_id,parent.external_id
		FOR SHARE OF parent`, scopeID, data)
	return err
}

func verifySnapshotOrigins(ctx context.Context, tx *sql.Tx, scopeID int64, data string) error {
	var changed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM jsonb_to_recordset($2::jsonb) AS incoming("ID" text,links jsonb)
		JOIN cmp_inventory_objects AS o ON (o.scope_id,o.external_id)=($1,incoming."ID")
		WHERE o.links->0->>'relation'='snapshot_of'
		  AND o.links->0 IS DISTINCT FROM incoming.links->0)`, scopeID, data).Scan(&changed)
	if err != nil {
		return err
	}
	if changed {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	return nil
}

func complete(ctx context.Context, tx *sql.Tx, id, generation int64, writeID string, kind provider.Kind) error {
	if _, err := tx.ExecContext(ctx, `UPDATE cmp_inventory_objects SET missing_generation=$2,
		bare_metal_offline_interrupted_at=CASE WHEN $3='bare-metal' THEN clock_timestamp() ELSE bare_metal_offline_interrupted_at END
		WHERE scope_id=$1 AND seen_generation<$2 AND removed_at IS NULL`, id, generation, kind); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM cmp_inventory_cursors WHERE scope_id=$1", id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE cmp_inventory_scopes SET
		running=false,cursor='',completed_at=statement_timestamp(),completed_credential_revision=credential_revision,last_page_write_id=$2
		WHERE scope_id=$1`, id, writeID)
	return err
}

func (s Store) Yield(ctx context.Context, claim Claim) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cmp_inventory_scopes SET lease_until=clock_timestamp()
		WHERE scope_id=$1 AND fence=$2 AND running`, claim.id, claim.fence)
	return err
}
