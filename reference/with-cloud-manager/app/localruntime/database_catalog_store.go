package localruntime

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const databaseCatalogKey = ` (j.tenant_id,j.project_id,j.connector_id)=($1,$2,$3)`
const databaseCatalogActive = ` EXISTS (
    SELECT FROM cmp_memberships m JOIN cmp_principals p USING (tenant_id,principal_id)
    WHERE (m.tenant_id,m.project_id,m.principal_id,m.revision)=(j.tenant_id,j.project_id,j.requester,j.membership_revision)
      AND m.active AND p.active
)`

func databaseCatalogGeneration(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, instance string, selection databaseCatalogSelection, filter string) (string, error) {
	var generation string
	if selection.mysql() {
		err := tx.QueryRowContext(ctx, `SELECT r.value #>> '{mysql_inventory,generation}'
            FROM cmp_local_connectors c CROSS JOIN LATERAL jsonb_array_elements(c.resources) r
            WHERE (c.tenant_id,c.project_id,c.connector_id)=($1,$2,$3) AND c.revoked_at IS NULL
              AND c.observed_at>statement_timestamp()-interval '90 seconds'
              AND r.value->>'kind'='mysql-instance' AND r.value->>'name'=$4
              AND r.value #>> '{mysql_inventory,status}'='observed'
              AND r.value #>> '{mysql_inventory,generation}' IS NOT NULL
              AND ($5='mysql-databases' OR (r.value #> '{mysql_inventory,grant_databases}') ? $6)
              AND ($5 NOT IN ('mysql-role-access','mysql-object-grants') OR (r.value #> '{mysql_inventory,role_accounts}') ? $7)
              AND ($5<>'mysql-object-grants' OR r.value #> '{mysql_inventory,object_grant_catalog}'='true'::jsonb) FOR SHARE OF c`,
			scope.Tenant, scope.Project, connector, instance, selection.kind(), selection.DatabaseName, filter).Scan(&generation)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrConflict
		}
		return generation, err
	}
	err := tx.QueryRowContext(ctx, `SELECT r.value #>> '{postgres_inventory,generation}'
		FROM cmp_local_connectors c CROSS JOIN LATERAL jsonb_array_elements(c.resources) r
		WHERE (c.tenant_id,c.project_id,c.connector_id)=($1,$2,$3) AND c.revoked_at IS NULL
		  AND c.observed_at>statement_timestamp()-interval '90 seconds'
		  AND r.value->>'kind'='postgres-instance' AND r.value->>'name'=$4
		  AND r.value #>> '{postgres_inventory,status}'='observed'
		  AND r.value #>> '{postgres_inventory,generation}' IS NOT NULL
		  AND CASE $5 WHEN 'databases' THEN true
		    WHEN 'roles' THEN r.value #> '{postgres_inventory,access_catalog}'='true'::jsonb
		    WHEN 'grants' THEN r.value #> '{postgres_inventory,access_catalog}'='true'::jsonb
		    ELSE r.value #> '{postgres_inventory,access_details}'='true'::jsonb END FOR SHARE OF c`,
		scope.Tenant, scope.Project, connector, instance, selection.kind()).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrConflict
	}
	return generation, err
}

func (s Store) requestDatabaseCatalog(ctx context.Context, token string, scope identity.Scope, connector string, input databaseCatalogInput) (databaseCatalogRead, error) {
	var read databaseCatalogRead
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectPermission(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.View)
		if err != nil {
			return err
		}
		generation, err := databaseCatalogGeneration(ctx, tx, scope, connector, input.Instance, input.databaseCatalogSelection, input.Filter)
		if err != nil {
			return err
		}
		after := ""
		if input.Previous != "" {
			var previous []byte
			err := tx.QueryRowContext(ctx, `SELECT result FROM cmp_local_postgres_catalog_reads j WHERE`+databaseCatalogKey+
				` AND id=$4 AND instance=$5 AND generation=$6 AND needle=$7 AND requester=$8 AND membership_revision=$9
				  AND view_kind=$10 AND database_oid=$11 AND database_name=$12
				  AND status='ready' AND expires_at>statement_timestamp()`,
				scope.Tenant, scope.Project, connector, input.Previous, input.Instance, generation, input.Filter, actor.Principal, member.Revision,
				input.kind(), input.DatabaseOID, input.DatabaseName).Scan(&previous)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrConflict
			}
			if err != nil {
				return err
			}
			var page databaseCatalogPage
			if err := json.Unmarshal(previous, &page); err != nil {
				return err
			}
			if !page.More || !page.matches(input.databaseCatalogSelection, "", input.Filter) {
				return ErrConflict
			}
			after = page.continuation(input.databaseCatalogSelection)
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cmp_local_postgres_catalog_reads j WHERE`+databaseCatalogKey+
			` AND expires_at>statement_timestamp()`, scope.Tenant, scope.Project, connector).Scan(&count); err != nil {
			return err
		}
		if count >= 512 {
			return ErrConflict
		}
		return tx.QueryRowContext(ctx, `INSERT INTO cmp_local_postgres_catalog_reads
			(tenant_id,project_id,connector_id,id,instance,generation,needle,after_name,requester,membership_revision,status,expires_at,view_kind,database_oid,database_name)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'pending',statement_timestamp()+interval '2 minutes',$11,$12,$13)
			RETURNING id,status,expires_at`, scope.Tenant, scope.Project, connector, rand.Text(), input.Instance,
			generation, input.Filter, after, actor.Principal, member.Revision, input.kind(), input.DatabaseOID, input.DatabaseName).Scan(&read.ID, &read.Status, &read.ExpiresAt)
	})
	return read, err
}

func (s Store) getDatabaseCatalog(ctx context.Context, token string, scope identity.Scope, connector, id string, mysql bool) (databaseCatalogRead, error) {
	var read databaseCatalogRead
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		var raw []byte
		err := tx.QueryRowContext(ctx, `SELECT j.id,j.status,j.expires_at,j.result FROM cmp_local_postgres_catalog_reads j
			JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
			WHERE`+databaseCatalogKey+` AND j.id=$4 AND j.requester=$5 AND j.expires_at>statement_timestamp()
			AND c.revoked_at IS NULL AND (j.view_kind IN ('mysql-databases','mysql-grants','mysql-role-access','mysql-object-grants'))=$6 AND`+databaseCatalogActive+`
            AND EXISTS (SELECT FROM jsonb_array_elements(c.resources) r WHERE r.value->>'name'=j.instance
                AND CASE WHEN $6 THEN r.value->>'kind'='mysql-instance'
                    AND r.value #>> '{mysql_inventory,generation}'=j.generation
                    AND r.value #>> '{mysql_inventory,status}'='observed'
                    AND (j.view_kind='mysql-databases' OR (r.value #> '{mysql_inventory,grant_databases}') ? j.database_name)
                    AND (j.view_kind NOT IN ('mysql-role-access','mysql-object-grants') OR (r.value #> '{mysql_inventory,role_accounts}') ? j.needle)
                    AND (j.view_kind<>'mysql-object-grants' OR r.value #> '{mysql_inventory,object_grant_catalog}'='true'::jsonb)
                    AND c.observed_at>statement_timestamp()-interval '90 seconds'
                  ELSE r.value->>'kind'='postgres-instance'
                    AND r.value #>> '{postgres_inventory,generation}'=j.generation
                    AND CASE j.view_kind WHEN 'databases' THEN true
			        WHEN 'roles' THEN r.value #> '{postgres_inventory,access_catalog}'='true'::jsonb
			        WHEN 'grants' THEN r.value #> '{postgres_inventory,access_catalog}'='true'::jsonb
			        ELSE r.value #> '{postgres_inventory,access_details}'='true'::jsonb END END)`,
			scope.Tenant, scope.Project, connector, id, actor.Principal, mysql).Scan(&read.ID, &read.Status, &read.ExpiresAt, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMissing
		}
		if err != nil || raw == nil {
			return err
		}
		return json.Unmarshal(raw, &read.Page)
	})
	return read, err
}

func (s Store) claimDatabaseCatalog(ctx context.Context, token string, scope identity.Scope, connector string, access int, mysql bool) (databaseCatalogClaim, error) {
	var claim databaseCatalogClaim
	err := s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		var work databaseCatalogWork
		err := tx.QueryRowContext(ctx, `WITH next AS (
			SELECT id FROM cmp_local_postgres_catalog_reads j WHERE`+databaseCatalogKey+`
			  AND expires_at>statement_timestamp() AND`+databaseCatalogActive+`
			  AND (status='pending' OR status='claimed' AND lease_until<=statement_timestamp())
              AND (view_kind IN ('mysql-databases','mysql-grants','mysql-role-access','mysql-object-grants'))=$6 AND ($6 OR $5>=2 OR view_kind='databases' OR $5=1 AND view_kind IN ('roles','grants'))
			ORDER BY expires_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		UPDATE cmp_local_postgres_catalog_reads j SET status='claimed',lease=$4,lease_until=statement_timestamp()+interval '20 seconds'
		FROM next WHERE`+databaseCatalogKey+` AND j.id=next.id RETURNING j.id,j.instance,j.generation,j.needle,j.after_name,j.lease,j.view_kind,j.database_oid,j.database_name`,
			scope.Tenant, scope.Project, connector, rand.Text(), access, mysql).Scan(&work.ID, &work.Instance, &work.Generation, &work.Filter, &work.After, &work.Lease,
			&work.View, &work.DatabaseOID, &work.DatabaseName)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err == nil {
			claim.Work = &work
		}
		return err
	})
	return claim, err
}

func (s Store) settleDatabaseCatalog(ctx context.Context, token string, scope identity.Scope, connector, id string, receipt databaseCatalogReceipt, mysql bool) error {
	if !validConnectorPreflightLease(receipt.Lease) ||
		receipt.Status != "ready" && receipt.Status != "unavailable" ||
		(receipt.Status == "ready") != (receipt.Page != nil) {
		return ErrInvalid
	}
	return s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		args := []any{scope.Tenant, scope.Project, connector, id, receipt.Lease, mysql}
		var after, instance, generation, status, filter string
		var selection databaseCatalogSelection
		err := tx.QueryRowContext(ctx, `SELECT j.after_name,j.instance,j.generation,j.status,j.needle,j.view_kind,j.database_oid,j.database_name FROM cmp_local_postgres_catalog_reads j
			WHERE`+databaseCatalogKey+` AND id=$4 AND lease=$5 AND (view_kind IN ('mysql-databases','mysql-grants','mysql-role-access','mysql-object-grants'))=$6 AND expires_at>statement_timestamp()
			  AND (status IN ('ready','unavailable') OR status='claimed' AND lease_until>statement_timestamp()) AND`+databaseCatalogActive+` FOR UPDATE`, args...).
			Scan(&after, &instance, &generation, &status, &filter, &selection.View, &selection.DatabaseOID, &selection.DatabaseName)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		var result *string
		if receipt.Page != nil {
			if !receipt.Page.matches(selection, after, filter) {
				return ErrInvalid
			}
			current, err := databaseCatalogGeneration(ctx, tx, scope, connector, instance, selection, filter)
			if err != nil || current != generation {
				return errors.Join(ErrConflict, err)
			}
			body, err := json.Marshal(receipt.Page)
			if err != nil {
				return err
			}
			value := string(body)
			result = &value
		}
		args = append(args[:5], receipt.Status, result)
		if status != "claimed" {
			var replay bool
			err := tx.QueryRowContext(ctx, `SELECT status=$6 AND result IS NOT DISTINCT FROM $7::jsonb
				FROM cmp_local_postgres_catalog_reads j WHERE`+databaseCatalogKey+` AND id=$4 AND lease=$5`, args...).Scan(&replay)
			if err == nil && !replay {
				return ErrConflict
			}
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE cmp_local_postgres_catalog_reads j SET status=$6,result=$7::jsonb
			WHERE`+databaseCatalogKey+` AND id=$4 AND lease=$5`, args...)
		return err
	})
}

func PruneDatabaseCatalog(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_postgres_catalog_reads`+scopeCondition+
		` AND expires_at<=statement_timestamp()`, tenant, project)
	return err
}
