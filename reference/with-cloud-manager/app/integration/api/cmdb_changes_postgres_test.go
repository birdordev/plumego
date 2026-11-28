package apitest

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"testing"

	"with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/cmdb"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceCMDBChanges(t *testing.T) {
	source, target := dbtest.Open(t), dbtest.Open(t)
	seedCMDBSource(t, source)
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
	execute := func(args []string, token string, out any) error {
		t.Helper()
		if !app.ValidCommand(args) {
			t.Fatalf("CMDB command was not registered: %v", args)
		}
		var body bytes.Buffer
		err := commands.RunCMDBCommand(ctx, target, args, server.URL, token, &body, server.Client().Transport)
		if err != nil {
			if body.Len() != 0 {
				t.Fatalf("failed command returned partial evidence: %s", &body)
			}
			return err
		}
		return json.Unmarshal(body.Bytes(), out)
	}
	sync := func(out *cmdb.Receipt, args ...string) error {
		t.Helper()
		command := append([]string{"cmdb-sync", "tenant", "home"}, args...)
		return execute(command, cmdbFixtureToken, out)
	}
	read := func(project string, after int64, expected error, args ...string) cmdb.ChangePage {
		t.Helper()
		command := append([]string{"cmdb-changes", "tenant", project, strconv.FormatInt(after, 10)}, args...)
		var page cmdb.ChangePage
		err := execute(command, "", &page)
		if !errors.Is(err, expected) {
			t.Fatalf("changes after %d: %v (want %v)", after, err, expected)
		}
		return page
	}

	var baseline cmdb.Receipt
	if err := sync(&baseline); err != nil || baseline.Generation != 1 || baseline.ChangesAvailable {
		t.Fatalf("legacy publication: %+v %v", baseline, err)
	}
	read("home", 0, cmdb.ErrChangeGap)
	cmdbExec(t, source, `UPDATE cmp_inventory_objects SET removed_at=clock_timestamp()
		WHERE external_id='i-one' AND scope_id IN (SELECT scope_id FROM cmp_inventory_scopes WHERE tenant_id='tenant');
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'i-new','first version','running',1 FROM cmp_inventory_scopes WHERE tenant_id='tenant' AND kind='instance'`)
	if err := sync(new(cmdb.Receipt), "--retain-change-generations", "2", "--max-removals", "0"); !errors.Is(err, cmdb.ErrRemovalLimit) {
		t.Fatalf("publication with denied removal did not fail: %v", err)
	}
	read("home", 2, cmdb.ErrChangeCursor)

	var first cmdb.Receipt
	if err := sync(&first, "--retain-change-generations", "2"); err != nil || first.Generation != 3 ||
		first.Upserted != 1 || first.Removed != 1 || !first.ChangesAvailable {
		t.Fatalf("captured publication: %+v %v", first, err)
	}
	page := read("home", baseline.Generation, nil, "--limit", "1")
	if page.Publication == nil || page.Publication.Generation != first.Generation || page.NextAfterChange == "" || len(page.Changes) != 1 {
		t.Fatalf("change page did not start with the next published generation: %+v", page)
	}
	read("shared", baseline.Generation, cmdb.ErrChangeCursor, "--after-change", page.NextAfterChange)
	cmdbExec(t, source, `UPDATE cmp_inventory_objects SET name='second version' WHERE external_id='i-new'`)
	var second cmdb.Receipt
	if err := sync(&second, "--retain-change-generations", "2"); err != nil || second.Generation <= first.Generation {
		t.Fatalf("second publication: %+v %v", second, err)
	}
	next := read("home", baseline.Generation, nil, "--limit", "1", "--after-change", page.NextAfterChange)
	if next.Publication == nil || next.Publication.Generation != first.Generation || next.NextAfterChange != "" || len(next.Changes) != 1 {
		t.Fatalf("paging crossed a published generation: %+v", next)
	}
	checkCMDBChangeAssets(t, append(page.Changes, next.Changes...), "first version")
	page = read("home", first.Generation, nil)
	if page.Publication == nil || page.Publication.Generation != second.Generation || len(page.Changes) != 1 {
		t.Fatalf("consumer did not move to the next change batch: %+v", page)
	}
	checkCMDBChangeAssets(t, page.Changes, "second version")

	cmdbExec(t, target, `ALTER TABLE cmp_cmdb_reconciliations ADD CONSTRAINT fixture_reject_receipt CHECK (generation<1) NOT VALID`)
	cmdbExec(t, source, `UPDATE cmp_inventory_objects SET name='third version' WHERE external_id='i-new'`)
	if err := sync(new(cmdb.Receipt), "--retain-change-generations", "2"); err == nil {
		t.Fatal("changes were committed without a publication receipt")
	}
	if missing := read("home", second.Generation, nil); missing.Publication != nil || len(missing.Changes) != 0 {
		t.Fatalf("failed publication leaked through the changes API: %+v", missing)
	}
	cmdbExec(t, target, `ALTER TABLE cmp_cmdb_reconciliations DROP CONSTRAINT fixture_reject_receipt`)
	cmdbExec(t, source, `UPDATE cmp_inventory_objects SET name='second version' WHERE external_id='i-new'`)
	var empty cmdb.Receipt
	if err := sync(&empty, "--retain-change-generations", "2"); err != nil || !empty.ChangesAvailable || empty.Upserted != 0 || empty.Removed != 0 {
		t.Fatalf("no-change publication: %+v %v", empty, err)
	}
	page = read("home", second.Generation, nil)
	if page.Publication == nil || page.Publication.Generation != empty.Generation || len(page.Changes) != 0 {
		t.Fatalf("no-change publication could not advance the checkpoint: %+v", page)
	}
	read("home", baseline.Generation, cmdb.ErrChangeGap)
}

func checkCMDBChangeAssets(t *testing.T, changes []cmdb.MirrorChange, name string) {
	t.Helper()
	upserted, removed := 0, 0
	for _, change := range changes {
		switch change.Action {
		case "upsert":
			var asset inventory.CMDBAsset
			if err := json.Unmarshal(change.Asset, &asset); err != nil || asset.Name != name || change.ID != "i-new" || asset.ID != change.ID {
				t.Fatalf("changed asset: %+v %v", change, err)
			}
			upserted++
		case "remove":
			if change.ID != "i-one" || change.Asset != nil {
				t.Fatalf("invalid removal record: %+v", change)
			}
			removed++
		default:
			t.Fatalf("invalid change action: %+v", change)
		}
	}
	if upserted != 1 || removed != len(changes)-1 {
		t.Fatalf("unexpected changes: %+v", changes)
	}
}
