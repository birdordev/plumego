package apitest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/cmdb"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceCMDBExport(t *testing.T) {
	source, target := dbtest.Open(t), dbtest.Open(t)
	seedCMDBSource(t, source)
	cmdbExec(t, source, `INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'i-export-'||lpad(n::text,4,'0'),repeat('fixture asset ',12),'running',1
		FROM cmp_inventory_scopes CROSS JOIN generate_series(1,240) AS n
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
	run := func(out io.Writer, name string, extra ...string) error {
		t.Helper()
		args := append([]string{name, "tenant", "home"}, extra...)
		if !app.ValidCommand(args) {
			t.Fatalf("CMDB command not registered: %v", args)
		}
		return commands.RunCMDBCommand(ctx, target, args, server.URL, cmdbFixtureToken, out, server.Client().Transport)
	}
	if err := run(io.Discard, "cmdb-export"); !errors.Is(err, cmdb.ErrNoReceipt) {
		t.Fatalf("empty mirror export: %v", err)
	}
	publish := func() (cmdb.Receipt, error) {
		var output bytes.Buffer
		var receipt cmdb.Receipt
		if err := run(&output, "cmdb-sync", "--retain-change-generations", "3"); err != nil {
			return receipt, err
		}
		err := json.Unmarshal(output.Bytes(), &receipt)
		return receipt, err
	}
	first, err := publish()
	if err != nil || first.Count != 241 {
		t.Fatalf("initial mirror: %+v %v", first, err)
	}
	var last cmdb.Receipt
	var output bytes.Buffer
	writer := &cmdbExportHook{Writer: &output, beforeWrite: func() error {
		_, err := source.ExecContext(ctx, `UPDATE cmp_inventory_objects SET name='updated during export' WHERE external_id='i-export-0240'`)
		if err != nil {
			return err
		}
		last, err = publish()
		return err
	}}
	if err := run(writer, "cmdb-export"); err != nil || last.Generation <= first.Generation {
		t.Fatalf("concurrent export and publish: %+v %v", last, err)
	}
	baseline := verifyCMDBExportFixture(t, server.URL, "home", output.Bytes(), nil)
	if baseline.Manifest.Mirror == nil || baseline.Manifest.Mirror.Generation != first.Generation ||
		baseline.Manifest.Mirror.SourceSnapshotSHA256 != first.SHA256 || baseline.Summary.Count != first.Count ||
		strings.Contains(output.String(), "updated during export") || strings.Contains(output.String(), "external tenant cloud host") {
		t.Fatalf("export mixed generations or projects: %+v", baseline)
	}
	verifyCMDBExportFixture(t, server.URL, "shared", output.Bytes(), cmdb.ErrInvalidSnapshot)
	verifyCMDBExportFixture(t, "https://other.example.test", "home", output.Bytes(), cmdb.ErrInvalidSnapshot)
	verifyCMDBExportFixture(t, server.URL, "home", output.Bytes()[:output.Len()-3], cmdb.ErrInvalidSnapshot)
	forged := bytes.Replace(output.Bytes(), []byte("fixture asset"), []byte("edited  asset"), 1)
	verifyCMDBExportFixture(t, server.URL, "home", forged, cmdb.ErrInvalidSnapshot)

	output.Reset()
	cursor := strconv.FormatInt(baseline.Manifest.Mirror.Generation, 10)
	if err := run(&output, "cmdb-changes", cursor); err != nil {
		t.Fatal(err)
	}
	var changes cmdb.ChangePage
	if err := json.Unmarshal(output.Bytes(), &changes); err != nil || changes.Publication == nil ||
		changes.Publication.Generation != last.Generation || len(changes.Changes) != 1 ||
		!bytes.Contains(changes.Changes[0].Asset, []byte("updated during export")) {
		t.Fatalf("export checkpoint did not resume the exact next generation: %s %v", output.String(), err)
	}
}

type cmdbExportHook struct {
	io.Writer
	beforeWrite func() error
}

func (w *cmdbExportHook) Write(p []byte) (int, error) {
	if w.beforeWrite != nil {
		call := w.beforeWrite
		w.beforeWrite = nil
		if err := call(); err != nil {
			return 0, err
		}
	}
	return w.Writer.Write(p)
}

func verifyCMDBExportFixture(t *testing.T, source, project string, data []byte, want error) cmdb.VerifiedExport {
	t.Helper()
	path := filepath.Join(t.TempDir(), "baseline.ndjson")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"cmdb-verify-export", "tenant", project, path}
	if !app.ValidCommand(args) {
		t.Fatal("offline CMDB verification command is not registered")
	}
	var output bytes.Buffer
	err := commands.RunCMDB(t.Context(), args, func(name string) string {
		if name != "CLOUD_MANAGER_API_URL" {
			t.Fatalf("offline verification accessed configuration %s", name)
		}
		return source
	}, &output)
	if !errors.Is(err, want) {
		t.Fatalf("verify baseline: %v want %v", err, want)
	}
	var result cmdb.VerifiedExport
	if want != nil {
		if output.Len() != 0 {
			t.Fatal("invalid export received a verification report")
		}
		return result
	}
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
