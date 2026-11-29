package apitest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/cmdb"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceCMDBConsumerRebase(t *testing.T) {
	original, recovered, target := dbtest.Open(t), dbtest.Open(t), dbtest.Open(t)
	ctx := t.Context()
	for _, db := range []*sql.DB{original, recovered} {
		if err := cmdb.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmdb.MigrateConsumer(ctx, target); err != nil {
		t.Fatal(err)
	}
	var payload atomic.Value
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", cmdb.MediaType)
		_, _ = w.Write(payload.Load().([]byte))
	}))
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	scope := cmdb.Project{Tenant: "tenant", Project: "home"}
	key := cmdb.MirrorKey{Source: server.URL, Scope: scope}
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	publish := func(db *sql.DB, minute int, name string, ids ...string) {
		t.Helper()
		payload.Store(rebaseSourceSnapshot(t, scope, start.Add(time.Duration(minute)*time.Minute), name, ids))
		if _, err := cmdb.NewStore(db).Sync(ctx, base, scope, cmdbFixtureToken, server.Client().Transport,
			cmdb.SyncOptions{RetainChangeGenerations: 4}); err != nil {
			t.Fatal(err)
		}
	}
	run := func(db *sql.DB, out any, want error, command string, extra ...string) {
		t.Helper()
		args := append([]string{command, key.Scope.Tenant, key.Scope.Project}, extra...)
		if !app.ValidCommand(args) {
			t.Fatalf("unregistered command %v", args)
		}
		var encoded bytes.Buffer
		err := commands.RunCMDBConsumerCommand(ctx, target, db, args, key.Source, &encoded)
		if !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", command, err, want)
		}
		if err != nil && encoded.Len() != 0 {
			t.Fatalf("%s returned partial output: %s", command, encoded.String())
		}
		if err == nil && out != nil {
			if err := json.Unmarshal(encoded.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	save := func(data []byte) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "baseline.ndjson")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	export := func(db *sql.DB) []byte {
		t.Helper()
		var data bytes.Buffer
		if err := cmdb.NewStore(db).Export(ctx, key, &data); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}

	publish(original, 1, "shared ancestor", "keep", "departed")
	publish(recovered, 1, "shared ancestor", "keep", "departed")
	for minute := 2; minute <= 4; minute++ {
		publish(original, minute, "original timeline", "keep", "departed")
	}
	oldFile := save(export(original))
	var old cmdb.ConsumerCheckpoint
	run(nil, &old, nil, "cmdb-consumer-restore", oldFile)
	run(original, nil, cmdb.ErrConsumerRebaseUnneeded, "cmdb-consumer-rebase", oldFile)
	run(recovered, nil, cmdb.ErrConsumerDiverged, "cmdb-consume")
	run(recovered, nil, cmdb.ErrConsumerRebaseBaseline, "cmdb-consumer-rebase", save(export(recovered)))

	publish(recovered, 5, "new timeline", "keep")
	recovery := export(recovered)
	file := save(recovery)
	run(nil, nil, cmdb.ErrStaleSnapshot, "cmdb-consumer-restore", file)
	run(recovered, nil, cmdb.ErrInvalidSnapshot, "cmdb-consumer-rebase", save(recovery[:len(recovery)-1]))
	run(recovered, nil, cmdb.ErrConsumerRebaseBaseline, "cmdb-consumer-rebase", save(resealCMDBExport(t, key, recovery, "new timeline")))
	var preview cmdb.ConsumerRebase
	run(recovered, &preview, nil, "cmdb-consumer-rebase", file)
	if preview.Previous != old || preview.Applied != nil || preview.Removals != 1 || preview.Baseline.Summary.Count != 1 {
		t.Fatalf("unexpected preview %+v", preview)
	}
	publish(recovered, 6, "current recovery", "keep")
	run(recovered, nil, cmdb.ErrConsumerRebaseBaseline, "cmdb-consumer-rebase", file, "--approve", preview.Fingerprint)
	newFile := save(export(recovered))
	run(recovered, nil, cmdb.ErrConsumerRebaseApproval, "cmdb-consumer-rebase", newFile, "--approve", preview.Fingerprint)
	run(recovered, &preview, nil, "cmdb-consumer-rebase", newFile)

	cmdbExec(t, target, `ALTER TABLE cmp_cmdb_consumer_rebases ADD CONSTRAINT reject_rebase CHECK (false) NOT VALID`)
	var discarded bytes.Buffer
	args := []string{"cmdb-consumer-rebase", "tenant", "home", newFile, "--approve", preview.Fingerprint}
	if err := commands.RunCMDBConsumerCommand(ctx, target, recovered, args, key.Source, &discarded); err == nil || discarded.Len() != 0 {
		t.Fatalf("failed audit write returned success: %v %s", err, discarded.String())
	}
	var actual cmdb.ConsumerCheckpoint
	run(nil, &actual, nil, "cmdb-consumer-status")
	if actual != old || consumerAssetCount(t, target, "home") != 2 {
		t.Fatal("failed audit write or preview changed consumer data")
	}
	cmdbExec(t, target, `ALTER TABLE cmp_cmdb_consumer_rebases DROP CONSTRAINT reject_rebase`)
	var applied cmdb.ConsumerRebase
	run(recovered, &applied, nil, "cmdb-consumer-rebase", newFile, "--approve", preview.Fingerprint)
	if applied.Applied == nil || applied.Applied.Generation != 3 || applied.Applied.Generation >= old.Generation ||
		applied.Fingerprint != preview.Fingerprint || consumerAssetCount(t, target, "home") != 1 {
		t.Fatalf("rebase did not replace the old timeline: %+v", applied)
	}
	run(recovered, nil, cmdb.ErrConsumerRebaseUnneeded, "cmdb-consumer-rebase", newFile, "--approve", preview.Fingerprint)
	run(nil, nil, cmdb.ErrStaleSnapshot, "cmdb-consumer-restore", oldFile)
	run(original, nil, cmdb.ErrConsumerDiverged, "cmdb-consume")

	publish(original, 8, "late original timeline", "departed")
	lateFile := save(export(original))
	run(nil, nil, cmdb.ErrConsumerRestoreMirror, "cmdb-consumer-restore", lateFile)
	run(recovered, nil, cmdb.ErrConsumerDiverged, "cmdb-consumer-restore", lateFile)
	run(original, nil, cmdb.ErrConsumerDiverged, "cmdb-consumer-restore", lateFile)
	run(recovered, nil, cmdb.ErrConsumerDiverged, "cmdb-consumer-restore",
		save(resealCMDBExport(t, key, export(recovered), "current recovery")))
	var survivingName string
	if err := target.QueryRowContext(ctx, `SELECT asset->>'name' FROM cmp_cmdb_consumer_assets
		WHERE (source_url,tenant_id,project_id,asset_id)=($1,$2,$3,'keep')`,
		key.Source, key.Scope.Tenant, key.Scope.Project).Scan(&survivingName); err != nil || survivingName != "current recovery" {
		t.Fatalf("rejected restore altered the surviving asset: %q %v", survivingName, err)
	}
	run(recovered, &actual, nil, "cmdb-consumer-restore", newFile)
	if actual != *applied.Applied {
		t.Fatal("replaying the active baseline replaced an unchanged checkpoint")
	}
	run(nil, &actual, nil, "cmdb-consumer-status")
	if actual != *applied.Applied || consumerAssetCount(t, target, "home") != 1 {
		t.Fatal("the rejected old timeline changed the recovered consumer")
	}

	var previous, current string
	if err := target.QueryRowContext(ctx, `SELECT evidence->'previous'->>'generation',evidence->'applied'->>'generation'
		FROM cmp_cmdb_consumer_rebases WHERE fingerprint=$1`, preview.Fingerprint).Scan(&previous, &current); err != nil ||
		previous != "4" || current != "3" {
		t.Fatalf("missing recovery evidence: %s → %s %v", previous, current, err)
	}
	publish(recovered, 7, "resumed", "keep", "new")
	var resumed cmdb.ConsumerRun
	run(recovered, &resumed, nil, "cmdb-consume")
	if resumed.Generation != 4 || !resumed.Advanced || consumerAssetCount(t, target, "home") != 2 {
		t.Fatalf("recovered mirror did not resume incrementally: %+v", resumed)
	}
}

func rebaseSourceSnapshot(t *testing.T, project cmdb.Project, captured time.Time, name string, ids []string) []byte {
	t.Helper()
	var output bytes.Buffer
	writer := cmdb.NewSnapshotWriter(&output, project)
	if err := writer.Start(captured); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err := writer.Asset(inventory.CMDBAsset{Account: "cloud", Region: "test", ID: id, Kind: provider.Instance,
			Provider: "tencent-cvm", Name: name, State: "observed", OwnerProject: project.Project,
			OwnershipRevision: 1, Links: []provider.Link{}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Finish(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func resealCMDBExport(t *testing.T, key cmdb.MirrorKey, original []byte, name string) []byte {
	t.Helper()
	baseline, err := cmdb.VerifyExport(t.Context(), key, bytes.NewReader(original))
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(original, []byte(name), []byte("forged projection"), 1)
	complete := bytes.LastIndex(changed, []byte("\n{\"type\":\"complete\"")) + 1
	if complete == 0 || bytes.Equal(original, changed) {
		t.Fatal("fixture did not modify an asset projection")
	}
	digest := sha256.Sum256(changed[:complete])
	return bytes.Replace(changed, []byte(baseline.Summary.SHA256), []byte(hex.EncodeToString(digest[:])), 1)
}
