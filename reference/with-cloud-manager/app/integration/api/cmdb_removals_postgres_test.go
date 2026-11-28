package apitest

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"testing"

	"with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/cmdb"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceCMDBRemovalApproval(t *testing.T) {
	source, target := dbtest.Open(t), dbtest.Open(t)
	seedCMDBSource(t, source)
	cmdbExec(t, source, `INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,asset,'fixture host','running',1
		FROM cmp_inventory_scopes CROSS JOIN (VALUES ('i-two'),('i-three')) AS entries(asset)
		WHERE tenant_id='tenant' AND kind='instance'`)
	api, err := routers.NewAPI(source, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(api)
	defer server.Close()
	ctx := t.Context()
	if err := cmdb.Migrate(ctx, target); err != nil {
		t.Fatal(err)
	}
	run := func(command string, out any, opts ...string) error {
		t.Helper()
		args := append([]string{command, "tenant", "home"}, opts...)
		if !app.ValidCommand(args) {
			t.Fatal("CMDB command was not registered")
		}
		var buffer bytes.Buffer
		err := commands.RunCMDBCommand(ctx, target, args, server.URL, cmdbFixtureToken, &buffer, server.Client().Transport)
		if err != nil {
			if buffer.Len() != 0 {
				t.Fatalf("failed sync returned a publication: %s", &buffer)
			}
			return err
		}
		return json.Unmarshal(buffer.Bytes(), out)
	}
	preview := func() cmdb.RemovalPreview {
		t.Helper()
		var result cmdb.RemovalPreview
		if err := run("cmdb-preview", &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	initial := preview()
	if initial.BaseGeneration != 0 || initial.Count != 3 || initial.Removals != 0 || initial.Fingerprint == "" {
		t.Fatalf("unexpected preview for new mirror: %+v", initial)
	}
	key := cmdb.MirrorKey{Source: server.URL, Scope: cmdb.Project{Tenant: "tenant", Project: "home"}}
	store := cmdb.NewStore(target)
	if _, err := store.Status(ctx, key); !errors.Is(err, cmdb.ErrNoReceipt) {
		t.Fatalf("preview published a receipt: %v", err)
	}
	var first cmdb.Receipt
	if err := run("cmdb-sync", &first, "--max-removals", "0"); err != nil || first.Generation != 1 || first.Count != 3 {
		t.Fatalf("initial guarded sync: %+v %v", first, err)
	}
	markRemoved := func(id string) {
		t.Helper()
		cmdbExec(t, source, `UPDATE cmp_inventory_objects SET removed_at=CASE WHEN external_id=$1 THEN now() END
			WHERE scope_id IN (SELECT scope_id FROM cmp_inventory_scopes WHERE tenant_id='tenant' AND kind='instance')`, id)
	}
	checkMirror := func(ids []string, generation int64) {
		t.Helper()
		var actual []string
		var encoded []byte
		err := target.QueryRowContext(ctx, `SELECT jsonb_agg(asset_id ORDER BY asset_id) FROM cmp_cmdb_assets
			WHERE (source_url,tenant_id,project_id)=($1,'tenant','home')`, server.URL).Scan(&encoded)
		if err == nil {
			err = json.Unmarshal(encoded, &actual)
		}
		status, statusErr := store.Status(ctx, key)
		if err != nil || statusErr != nil || status.Generation != generation || !reflect.DeepEqual(ids, actual) {
			t.Fatalf("unexpected mirror state %v %+v %v %v", actual, status, err, statusErr)
		}
	}
	markRemoved("i-one")
	approved := preview()
	if approved.BaseGeneration != first.Generation || approved.Removals != 1 || approved.Count != 2 ||
		len(approved.Sample) != 1 || approved.Sample[0].ID != "i-one" {
		t.Fatalf("wrong removal preview: %+v", approved)
	}
	if err := run("cmdb-sync", new(cmdb.Receipt), "--max-removals", "0"); !errors.Is(err, cmdb.ErrRemovalLimit) {
		t.Fatalf("removal limit was not enforced: %v", err)
	}
	markRemoved("i-two")
	if err := run("cmdb-sync", new(cmdb.Receipt), "--approve-removals", approved.Fingerprint); !errors.Is(err, cmdb.ErrRemovalFingerprint) {
		t.Fatalf("same-size substitution passed the previous approval: %v", err)
	}
	checkMirror([]string{"i-one", "i-three", "i-two"}, first.Generation)

	current := preview()
	if current.Removals != 1 || current.Fingerprint == approved.Fingerprint ||
		len(current.Sample) != 1 || current.Sample[0].ID != "i-two" {
		t.Fatalf("new preview missed substituted removal: %+v", current)
	}
	var published cmdb.Receipt
	if err := run("cmdb-sync", &published, "--max-removals", "1", "--approve-removals", current.Fingerprint); err != nil || published.Removed != 1 {
		t.Fatalf("approved removal failed: %+v %v", published, err)
	}
	checkMirror([]string{"i-one", "i-three"}, published.Generation)

	zero := preview()
	if zero.Removals != 0 {
		t.Fatalf("published removal was proposed again: %+v", zero)
	}
	if err := run("cmdb-sync", &published, "--max-removals", "0"); err != nil {
		t.Fatal(err)
	}
	if err := run("cmdb-sync", new(cmdb.Receipt), "--approve-removals", zero.Fingerprint); !errors.Is(err, cmdb.ErrRemovalFingerprint) {
		t.Fatalf("approval survived a concurrent baseline change: %v", err)
	}
	checkMirror([]string{"i-one", "i-three"}, published.Generation)
}
