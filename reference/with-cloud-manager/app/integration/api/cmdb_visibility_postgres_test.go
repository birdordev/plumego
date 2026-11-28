package apitest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/cmdb"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceCMDBRejectsRevokedAccountStream(t *testing.T) {
	source, target := dbtest.Open(t), dbtest.Open(t)
	seedCMDBSource(t, source)
	cmdbExec(t, source, `INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'i-shared-'||n,'shared fixture computer','running',1
		FROM cmp_inventory_scopes CROSS JOIN generate_series(1,240) AS n
		WHERE tenant_id='tenant' AND kind='instance'`)
	api, err := routers.NewAPI(source, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmdb.Migrate(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	var revoke atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if revoke.Swap(false) {
			w = &cmdbChangeOnFirstWrite{ResponseWriter: w, change: func() error {
				_, err := source.ExecContext(r.Context(), `DELETE FROM cmp_cloud_account_grants
					WHERE (tenant_id,account_id,project_id)=('tenant','account','shared')`)
				return err
			}}
		}
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	syncMirror := func() (cmdb.Receipt, error) {
		t.Helper()
		var out bytes.Buffer
		err := commands.RunCMDBCommand(t.Context(), target, []string{"cmdb-sync", "tenant", "shared"},
			server.URL, cmdbFixtureToken, &out, server.Client().Transport)
		if err != nil {
			return cmdb.Receipt{}, err
		}
		var r cmdb.Receipt
		err = json.Unmarshal(out.Bytes(), &r)
		return r, err
	}
	first, err := syncMirror()
	if err != nil || first.Count != 242 {
		t.Fatalf("initial mirror: %+v %v", first, err)
	}
	revoke.Store(true)
	if _, err := syncMirror(); !errors.Is(err, cmdb.ErrInvalidSnapshot) {
		t.Fatalf("stale authorized stream could be published: %v", err)
	}
	key := cmdb.MirrorKey{Source: server.URL, Scope: cmdb.Project{Tenant: "tenant", Project: "shared"}}
	saved, err := cmdb.NewStore(target).Status(t.Context(), key)
	if err != nil || saved.Generation != first.Generation || saved.Count != first.Count {
		t.Fatalf("revoked in-flight stream changed the mirror receipt: %+v %v", saved, err)
	}
	last, err := syncMirror()
	if err != nil || last.Removed != 241 || last.Count != 1 {
		t.Fatalf("new snapshot did not reconcile authorized projection: %+v %v", last, err)
	}
}

type cmdbChangeOnFirstWrite struct {
	http.ResponseWriter
	change func() error
}

func (w *cmdbChangeOnFirstWrite) Write(p []byte) (int, error) {
	if w.change != nil {
		change := w.change
		w.change = nil
		if err := change(); err != nil {
			return 0, err
		}
	}
	return w.ResponseWriter.Write(p)
}

func TestAcceptanceCMDBVisibilityRecheck(t *testing.T) {
	db := dbtest.Open(t)
	seedCMDBSource(t, db)
	store := inventory.NewStore(db)
	run := func(project string, change func(context.Context) error, want error) {
		t.Helper()
		changed := false
		err := store.StreamCMDB(t.Context(), cmdbFixtureToken, identity.Scope{Tenant: "tenant", Project: project},
			func(time.Time) error { return nil }, func(inventory.CMDBAsset) error {
				if changed {
					return nil
				}
				changed = true
				return change(t.Context())
			})
		if !changed || !errors.Is(err, want) {
			t.Fatalf("visibility recheck: changed=%t err=%v want=%v", changed, err, want)
		}
	}
	run("shared", func(ctx context.Context) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM cmp_cloud_account_grants WHERE (tenant_id,project_id)=('tenant','shared')`)
		return errors.Join(err, tx.Rollback())
	}, nil)
	run("shared", func(ctx context.Context) error {
		_, err := db.ExecContext(ctx, `DELETE FROM cmp_cloud_account_grants WHERE (tenant_id,project_id)=('tenant','shared');
			INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('tenant','account','shared')`)
		return err
	}, identity.ErrForbidden)
	run("home", func(ctx context.Context) error {
		_, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE tenant_id='outside'`)
		return err
	}, nil)
	run("home", func(ctx context.Context) error {
		_, err := db.ExecContext(ctx, `INSERT INTO cmp_asset_tag_assignments (tenant_id,scope_id,external_id,state,project_id,revision)
			SELECT tenant_id,scope_id,'i-one','mapped','shared',2 FROM cmp_inventory_scopes WHERE tenant_id='tenant' AND kind='instance'`)
		return err
	}, identity.ErrForbidden)
	run("shared", func(ctx context.Context) error {
		_, err := db.ExecContext(ctx, `INSERT INTO cmp_asset_ownership (tenant_id,scope_id,external_id,project_id,revision)
			SELECT tenant_id,scope_id,'i-one','home',3 FROM cmp_inventory_scopes WHERE tenant_id='tenant' AND kind='instance'`)
		return err
	}, identity.ErrForbidden)
}
