package cloudtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	paneldelivery "with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/delivery"
)

type panelAdmissionDrill struct {
	source   delivery.AdmissionArchive
	isolated pitrCluster
	from     time.Time
}

func preparePanelAdmissionDrill(t *testing.T, cli, profileFile string, profile paneldelivery.PanelSnapshotProfile, panelSocket string) *panelAdmissionDrill {
	t.Helper()
	source, isolated, _ := newPITRClusters(t)
	archive := delivery.NewAdmissionArchive(source.start(t))
	if err := archive.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	service, err := os.ReadFile(profile.ServiceFile)
	if err != nil {
		t.Fatal(err)
	}
	writeService := func(socket string) {
		t.Helper()
		body := string(service) + "\n[admission-archive]\nhost=" + socket + "\nport=5432\nuser=postgres\nsslmode=disable\n"
		if err := os.WriteFile(profile.ServiceFile, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeService(panelSocket)
	writePanelScheduleJSON(t, profileFile, profile)
	cmd := exec.CommandContext(t.Context(), cli, "panel-backup", "-panel-backup-profile", profileFile)
	if output, err := cmd.CombinedOutput(); err == nil || !bytes.Contains(output, []byte("cannot verify source database for admission-archive.dump")) {
		t.Fatalf("backup accepted the panel as the independent admission archive: %v %s", err, output)
	}
	if _, err := os.Stat(filepath.Join(profile.Repository, profile.BackupID)); !os.IsNotExist(err) {
		t.Fatalf("failed companion backup published a partial recovery point: %v", err)
	}

	writeService(source.socket)
	drill := &panelAdmissionDrill{source: archive, isolated: isolated, from: time.Now().UTC().Truncate(time.Microsecond)}
	drill.record(t, 1)
	return drill
}

func (d *panelAdmissionDrill) record(t *testing.T, sequence int) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	event := delivery.AdmissionEvent{
		DeliveryID: fmt.Sprintf("cfa5dc70-c4ea-4fe0-96cd-%012d", sequence), Sequence: fmt.Sprint(sequence),
		SchemaVersion: 1, Type: delivery.AdmissionTopic, OccurredAt: now, AcceptedAt: now,
		Tenant: "tenant", Project: "project", OperationID: fmt.Sprintf("drill-op-%d", sequence),
		Account: "test-account", Region: "test-region", ResourceKind: "instance", Action: "start", Status: "queued",
	}
	event.AdmissionID = "cmp-op-admission-v1:" + event.OperationID
	body, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	binding := delivery.ArchiveBinding{Source: pitrArchiveSource, Tenant: "tenant", Project: "project"}
	if err := d.source.Record(t.Context(), binding, event, body); err != nil {
		t.Fatal(err)
	}
}

func (d *panelAdmissionDrill) verifyRestore(t *testing.T, destination string) {
	t.Helper()
	target := startPanelRestorePostgres(t, d.isolated)
	pitrCommand(t, "pg_restore", "--dbname", d.isolated.dsn(), "--no-password", "--single-transaction",
		"--no-owner", "--no-privileges", "--no-tablespaces", filepath.Join(destination, "admission-archive.dump"))
	until := time.Now().UTC().Truncate(time.Microsecond)
	original, err := d.source.Export(t.Context(), pitrArchiveSource, d.from, until)
	if err != nil || len(original.Receipts) != 2 {
		t.Fatalf("expected both original receipts: count %d, error %v", len(original.Receipts), err)
	}
	recovered, err := delivery.NewAdmissionArchive(target).Export(t.Context(), pitrArchiveSource, d.from, until)
	if err != nil || len(recovered.Receipts) != 1 || recovered.Receipts[0].ConfirmedAt == nil ||
		!reflect.DeepEqual(recovered.Receipts[0], original.Receipts[0]) {
		t.Fatalf("restored archive did not preserve the original confirmed receipt: count %d, error %v", len(recovered.Receipts), err)
	}
}
