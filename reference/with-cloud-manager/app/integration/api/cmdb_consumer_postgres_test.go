package apitest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/cmdb"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceCMDBConsumer(t *testing.T) {
	source, mirror, target := dbtest.Open(t), dbtest.Open(t), dbtest.Open(t)
	seedCMDBSource(t, source)
	api, err := routers.NewAPI(source, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := cmdb.Migrate(ctx, mirror); err != nil {
		t.Fatal(err)
	}
	run := func(args []string, out any) error {
		t.Helper()
		if !app.ValidCommand(args) {
			t.Fatalf("unregistered consumer command: %v", args)
		}
		var output bytes.Buffer
		err := commands.RunCMDBConsumerCommand(ctx, target, mirror, args, server.URL, &output)
		if err == nil && out != nil {
			return json.Unmarshal(output.Bytes(), out)
		}
		if err != nil && output.Len() != 0 {
			t.Fatalf("failed command wrote a partial checkpoint: %v", err)
		}
		return err
	}
	if err := run([]string{"cmdb-consumer-migrate"}, nil); err != nil {
		t.Fatal(err)
	}
	get := func(project string) cmdb.ConsumerCheckpoint {
		t.Helper()
		var result cmdb.ConsumerCheckpoint
		if err := run([]string{"cmdb-consumer-status", "tenant", project}, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	restore := func(project, file string, want error) cmdb.ConsumerCheckpoint {
		t.Helper()
		var result cmdb.ConsumerCheckpoint
		if err := run([]string{"cmdb-consumer-restore", "tenant", project, file}, &result); !errors.Is(err, want) {
			t.Fatalf("restore %s: %v, want %v", project, err, want)
		}
		return result
	}
	apply := func(want error) cmdb.ConsumerRun {
		t.Helper()
		var result cmdb.ConsumerRun
		if err := run([]string{"cmdb-consume", "tenant", "home"}, &result); !errors.Is(err, want) {
			t.Fatalf("consume: %v, want %v", err, want)
		}
		return result
	}
	mirrorStore := cmdb.NewStore(mirror)
	publish := func(project string, options cmdb.SyncOptions, want error) cmdb.Receipt {
		t.Helper()
		result, err := mirrorStore.Sync(ctx, base, cmdb.Project{Tenant: "tenant", Project: project}, cmdbFixtureToken, server.Client().Transport, options)
		if !errors.Is(err, want) {
			t.Fatalf("publication: %v, want %v", err, want)
		}
		return result
	}
	export := func(project string) []byte {
		t.Helper()
		var out bytes.Buffer
		key := cmdb.MirrorKey{Source: server.URL, Scope: cmdb.Project{Tenant: "tenant", Project: project}}
		if err := mirrorStore.Export(ctx, key, &out); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	write := func(data []byte) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "snapshot.ndjson")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	apply(cmdb.ErrConsumerNeedsBaseline)
	options := cmdb.SyncOptions{RetainChangeGenerations: 2}
	first := publish("home", options, nil)
	baseline := export("home")
	baselineFile := write(baseline)
	restore("shared", baselineFile, cmdb.ErrInvalidSnapshot)
	restore("home", write(baseline[:len(baseline)-1]), cmdb.ErrInvalidSnapshot)
	apply(cmdb.ErrConsumerNeedsBaseline)
	checkpoint := restore("home", baselineFile, nil)
	if checkpoint.Generation != first.Generation || checkpoint.Count != first.Count || checkpoint.SourceSHA256 != first.SHA256 ||
		checkpoint.Mode != "baseline" || !restore("home", baselineFile, nil).AppliedAt.Equal(checkpoint.AppliedAt) {
		t.Fatalf("unexpected baseline or restore replay: %+v", checkpoint)
	}
	before := consumerAssetCount(t, target, "home")
	publish("shared", options, nil)
	shared := restore("shared", write(export("shared")), nil)

	cmdbExec(t, source, `UPDATE cmp_inventory_objects SET removed_at=clock_timestamp() WHERE external_id='i-one'
		AND scope_id IN (SELECT scope_id FROM cmp_inventory_scopes WHERE tenant_id='tenant');
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'new-'||n,'new instance','running',1 FROM cmp_inventory_scopes CROSS JOIN generate_series(1,125) AS n
		WHERE tenant_id='tenant' AND kind='instance'`)
	denied := options
	denied.Removals.MaxRemovals = new(int64)
	publish("home", denied, cmdb.ErrRemovalLimit)
	second := publish("home", options, nil)
	if second.Generation != first.Generation+2 || second.Upserted <= cmdb.MaxChangePage || second.Removed != 1 {
		t.Fatalf("fixture did not span multiple pages and skip a rejected issuance: %+v", second)
	}

	var journalDigest string
	if err := mirror.QueryRowContext(ctx, `SELECT changes_sha256 FROM cmp_cmdb_reconciliations
		WHERE project_id='home' AND generation=$1`, second.Generation).Scan(&journalDigest); err != nil {
		t.Fatal(err)
	}
	cmdbExec(t, mirror, `UPDATE cmp_cmdb_reconciliations SET changes_sha256=NULL WHERE project_id='home' AND generation=$1`, second.Generation)
	apply(cmdb.ErrChangeGap)
	if get("home") != checkpoint {
		t.Fatal("a publication without a digest advanced the checkpoint")
	}
	cmdbExec(t, mirror, `UPDATE cmp_cmdb_reconciliations SET changes_sha256=$2 WHERE project_id='home' AND generation=$1`, second.Generation, journalDigest)

	cmdbExec(t, mirror, `UPDATE cmp_cmdb_reconciliations SET upserted=upserted+1 WHERE project_id='home' AND generation=$1`, second.Generation)
	apply(cmdb.ErrConsumerDiverged)
	cmdbExec(t, mirror, `UPDATE cmp_cmdb_reconciliations SET upserted=upserted-1 WHERE project_id='home' AND generation=$1`, second.Generation)
	rewrite := `UPDATE cmp_cmdb_asset_changes SET asset=jsonb_set(asset,'{name}',to_jsonb($2::text))
		WHERE project_id='home' AND generation=$1 AND change_id=(SELECT max(change_id) FROM cmp_cmdb_asset_changes
			WHERE project_id='home' AND generation=$1 AND action='upsert')`
	cmdbExec(t, mirror, rewrite, second.Generation, "tampered name with unchanged counts")
	apply(cmdb.ErrConsumerDiverged)
	if get("home") != checkpoint || consumerAssetCount(t, target, "home") != before {
		t.Fatal("same-count corruption changed the consumer assets or checkpoint")
	}
	cmdbExec(t, mirror, rewrite, second.Generation, "new instance")

	cmdbExec(t, target, `ALTER TABLE cmp_cmdb_consumer_checkpoints ADD CONSTRAINT fixture_reject_checkpoint CHECK (generation=1) NOT VALID`)
	if err := run([]string{"cmdb-consume", "tenant", "home"}, new(cmdb.ConsumerRun)); err == nil {
		t.Fatal("failed checkpoint write accepted a publication")
	}
	if get("home").Generation != first.Generation || consumerAssetCount(t, target, "home") != before {
		t.Fatal("target changes escaped the failed checkpoint transaction")
	}
	cmdbExec(t, target, `ALTER TABLE cmp_cmdb_consumer_checkpoints DROP CONSTRAINT fixture_reject_checkpoint`)
	checkConcurrentCMDBConsumption(t, target, mirrorStore, server.URL, second)
	if get("home").Generation != second.Generation || consumerAssetCount(t, target, "home") != second.Count ||
		get("shared") != shared || consumerAssetCount(t, target, "shared") != shared.Count {
		t.Fatal("consumer diverged or changed another project")
	}
	restore("home", baselineFile, cmdb.ErrStaleSnapshot)

	options.RetainChangeGenerations = 1
	cmdbExec(t, source, `UPDATE cmp_inventory_objects SET removed_at=clock_timestamp() WHERE external_id='new-1'`)
	publish("home", options, nil)
	cmdbExec(t, source, `UPDATE cmp_inventory_objects SET name='recovered from baseline' WHERE external_id='new-2'`)
	latest := publish("home", options, nil)
	apply(cmdb.ErrChangeGap)
	if get("home").Generation != second.Generation {
		t.Fatal("retention gap advanced the checkpoint")
	}
	if got := restore("home", write(export("home")), nil); got.Generation != latest.Generation || got.Count != latest.Count {
		t.Fatalf("rebuild did not recover the current generation: %+v", got)
	}
	var name string
	if err := target.QueryRowContext(ctx, `SELECT asset->>'name' FROM cmp_cmdb_consumer_assets WHERE project_id='home' AND asset_id='new-2'`).
		Scan(&name); err != nil || name != "recovered from baseline" || consumerAssetCount(t, target, "home") != latest.Count {
		t.Fatalf("rebuild did not replace the missing and updated rows: %q %v", name, err)
	}
	empty := publish("home", options, nil)
	if got := apply(nil); !got.Advanced || got.Generation != empty.Generation || got.Mode != "incremental" {
		t.Fatalf("empty publication did not advance the checkpoint: %+v", got)
	}
	if caughtUp := apply(nil); caughtUp.Advanced || caughtUp.Generation != empty.Generation {
		t.Fatalf("caught-up consumer returned an unexpected checkpoint: %+v", caughtUp)
	}
	cmdbExec(t, mirror, `UPDATE cmp_cmdb_reconciliations SET digest=repeat('b',64) WHERE project_id='home' AND generation=$1`, empty.Generation)
	apply(cmdb.ErrConsumerDiverged)
	if get("home").SourceSHA256 != empty.SHA256 {
		t.Fatal("diverged mirror overwrote the consumer checkpoint")
	}
}

func consumerAssetCount(t *testing.T, db *sql.DB, project string) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_cmdb_consumer_assets WHERE project_id=$1", project).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func checkConcurrentCMDBConsumption(t *testing.T, target *sql.DB, mirror cmdb.Store, source string, want cmdb.Receipt) {
	t.Helper()
	consumer := cmdb.NewConsumerStore(target)
	key := cmdb.MirrorKey{Source: source, Scope: want.Project}
	type outcome struct {
		result cmdb.ConsumerRun
		err    error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() {
			result, err := consumer.Consume(t.Context(), mirror, key)
			results <- outcome{result, err}
		}()
	}
	var successes int
	for range 2 {
		r := <-results
		if r.err != nil || r.result.Generation != want.Generation || r.result.SourceSHA256 != want.SHA256 {
			t.Fatalf("concurrent consumption returned wrong evidence: %+v %v", r.result, r.err)
		}
		if r.result.Advanced {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("wanted exactly one commit, got %d", successes)
	}
}
