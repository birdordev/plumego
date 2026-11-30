package controller

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceInventoryControllerRetriesDatabaseWithoutRepeatingCollection(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	for _, migrate := range []func(context.Context, *sql.DB) error{identity.Migrate, inventory.Migrate, Migrate} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','project');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
			VALUES ('tenant','cloud','project','tencent-cvm','fixture/reader','fixture-remote','read_only');
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds)
			VALUES ('tenant','cloud','ap-guangzhou','instance',600);
		CREATE TABLE fixture_db_fault (claim_blocked boolean, publish_blocked boolean);
		INSERT INTO fixture_db_fault VALUES (true,true);
		CREATE SEQUENCE fixture_failed_claim;
		CREATE SEQUENCE fixture_failed_publish;
		CREATE TABLE fixture_publication (schedule_id bigint PRIMARY KEY, fence bigint NOT NULL);
		CREATE FUNCTION fixture_claim_fault() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.lease_until IS NOT NULL AND (SELECT claim_blocked FROM fixture_db_fault) THEN
				PERFORM nextval('fixture_failed_claim');
				RAISE EXCEPTION 'fixture promotion window' USING ERRCODE='25006';
			END IF;
			RETURN NEW;
		END $$;
		CREATE FUNCTION fixture_publish_fault() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF (SELECT publish_blocked FROM fixture_db_fault) THEN
				PERFORM nextval('fixture_failed_publish');
				RAISE EXCEPTION 'fixture serialization failure' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_claim BEFORE UPDATE ON cmp_inventory_schedules
			FOR EACH ROW EXECUTE FUNCTION fixture_claim_fault();
		CREATE TRIGGER fixture_publish BEFORE INSERT ON fixture_publication
			FOR EACH ROW EXECUTE FUNCTION fixture_publish_fault();`)

	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	done := make(chan struct{})
	var runErr error
	var collections atomic.Int32
	go func() {
		defer close(done)
		runErr = NewStore(db).Run(runCtx, func(_ context.Context, task Task) (Publish, error) {
			collections.Add(1)
			return func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO fixture_publication VALUES ($1,$2)`, task.Lease.ID, task.Lease.Fence)
				return err
			}, nil
		})
	}()
	defer func() {
		cancel()
		<-done
	}()
	wait := func(query string) {
		t.Helper()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			var ready bool
			if err := db.QueryRowContext(runCtx, query).Scan(&ready); err != nil {
				t.Fatal(err)
			}
			if ready {
				return
			}
			select {
			case <-done:
				t.Fatalf("scheduler exited while waiting for %q: %v", query, runErr)
			case <-runCtx.Done():
				t.Fatalf("scheduler did not reach %q", query)
			case <-ticker.C:
			}
		}
	}
	wait(`SELECT is_called FROM fixture_failed_claim`)
	exec(`UPDATE fixture_db_fault SET claim_blocked=false`)
	wait(`SELECT is_called FROM fixture_failed_publish`)
	exec(`UPDATE fixture_db_fault SET publish_blocked=false`)
	wait(`SELECT EXISTS(SELECT FROM fixture_publication p JOIN cmp_inventory_schedules s USING (schedule_id)
		JOIN cmp_inventory_account_dispatch d USING (tenant_id,account_id)
		WHERE s.fence=p.fence AND s.last_outcome='success' AND s.lease_until IS NULL AND d.lease_until IS NULL)`)
	if got := collections.Load(); got != 1 {
		t.Fatalf("collection ran %d times", got)
	}
	cancel()
	<-done
	if runErr != nil {
		t.Fatal(runErr)
	}
}
