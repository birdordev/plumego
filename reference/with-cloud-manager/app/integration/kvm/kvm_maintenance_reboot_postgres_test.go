package kvmtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/internal/kvm"
)

func TestAcceptanceKVMMaintenanceRebootEvidence(t *testing.T) {
	db, first, second := prepareKVM(t)
	host := maintenanceHostPath
	windows := maintenanceWindowsPath
	window := windows + "/reboot-required"
	start := kvm.HostMaintenanceWindowInput{ID: "reboot-required", RequireReboot: true}
	call := func(handler http.Handler, method, target, match string, body any, status int, result any) {
		t.Helper()
		expectKVM(t, kvmRequest(t, handler, fixtureKVMAdmin, method, target, match, "", body), status, result)
	}
	call(first, "POST", fixtureKVMSite+"/hosts", "", fixtureKVMHost(), 201, nil)
	call(first, "PATCH", host, `"1"`, kvm.HostChange{Action: "drain"}, 200, nil)
	fixtureReportEmptyHost(t, first, 2, 1)
	call(first, "POST", windows, `"2"`, start, 409, nil)

	server := httptest.NewTLSServer(second)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL + host)
	if err != nil {
		t.Fatal(err)
	}
	const beforeBoot = "eaf3c8a9-8517-4875-8f30-6fb17c384da1"
	const earlyBoot = "a7fcb019-44f0-488d-b082-bccd8765ebb5"
	const afterBoot = "7d6b1a8d-9c17-477c-86b8-8fa81122bffa"
	observe := func(boot string) string {
		t.Helper()
		probe := fixtureKVMProbe(t, fixtureKVMUUID, "", 64_000)
		probe.ReadBootID = func(context.Context) ([]byte, error) { return []byte(boot + "\n"), nil }
		limits := strings.NewReader(`{"vcpu":4,"memory_mib":4096,"disk_mib":16384}`)
		if err := kvmapp.ObserveKVMHost(t.Context(), target, "host-one", "1", fixtureKVMAgent, limits, &bytes.Buffer{},
			server.Client().Transport, probe); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256([]byte(fixtureKVMUUID + "\n" + boot))
		return hex.EncodeToString(digest[:])
	}
	before := observe(beforeBoot)
	if state := kvmMaintenanceFixture(t, first, host); !state.BootObserved || !state.Ready {
		t.Fatalf("fresh boot baseline missing: %+v", state)
	}
	var started kvm.HostMaintenanceWindow
	call(first, "POST", windows, `"2"`, start, 201, &started)
	if !started.RequireReboot || started.StartBootIDSHA256 == nil || *started.StartBootIDSHA256 != before ||
		started.RebootArmedAt != nil || started.FinishBootIDSHA256 != nil {
		t.Fatalf("incorrect reboot maintenance receipt: %+v", started)
	}
	call(second, "POST", windows, `"2"`, start, 201, nil)
	call(second, "POST", windows, `"2"`, kvm.HostMaintenanceWindowInput{ID: start.ID}, 409, nil)
	if state := kvmMaintenanceFixture(t, first, host); !state.RebootRequired || state.RebootArmed || state.RebootObserved {
		t.Fatalf("the window was armed before accepting its baseline: %+v", state)
	}
	early := observe(earlyBoot)
	if state := kvmMaintenanceFixture(t, first, host); !state.Ready || !state.BootObserved || !state.RebootArmed || state.RebootObserved {
		t.Fatalf("first observation after start was mistaken for a reboot after the baseline: %+v", state)
	}
	observe(beforeBoot)
	if state := kvmMaintenanceFixture(t, second, host); !state.RebootArmed || state.RebootObserved {
		t.Fatalf("observation from the pre-window boot confirmed a reboot: %+v", state)
	}
	call(second, "POST", window+"/finish", `"3"`, nil, 409, nil)

	// 升级前的完成请求仅填写空清单字段。
	_, err = db.ExecContext(t.Context(), `UPDATE cmp_kvm_host_maintenance_windows AS w
		SET finished_by='administrator',finished_at=clock_timestamp(),finished_revision=h.revision,
		    finished_generation=h.generation,finish_empty_inventory_at=h.reported_at
		FROM cmp_kvm_hosts AS h WHERE (w.tenant_id,w.project_id,w.site_id,w.host_id)=(h.tenant_id,h.project_id,h.site_id,h.host_id)
		    AND w.maintenance_id='reboot-required'`)
	var rejected *pgconn.PgError
	if !errors.As(err, &rejected) || rejected.ConstraintName != "cmp_kvm_maintenance_reboot_observed" {
		t.Fatalf("legacy completion did not hit the reboot constraint: %v", err)
	}
	after := observe(afterBoot)
	if state := kvmMaintenanceFixture(t, second, host); !state.Ready || !state.RebootObserved {
		t.Fatalf("new boot was not visible: %+v", state)
	}
	var latest kvm.Host
	call(first, http.MethodGet, host, "", nil, 200, &latest)
	replayed := kvm.Report{UUID: latest.UUID, Generation: latest.Generation, Sequence: latest.Sequence, Capacity: latest.Capacity,
		Inventory: &kvm.CapacityInventory{HostRevision: latest.Revision, Domains: []string{}, BootIDSHA256: before}}
	expectKVM(t, kvmRequest(t, first, fixtureKVMAgent, "PUT", host+"/capacity", "", "", replayed), 412, nil)
	replayed.Inventory.BootIDSHA256 = after
	expectKVM(t, kvmRequest(t, second, fixtureKVMAgent, "PUT", host+"/capacity", "", "", replayed), 200, nil)

	// 升级前的容量上报推进空清单序号，保留原有启动证据字段。
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_kvm_hosts SET sequence=sequence+1,reported_at=clock_timestamp(),
		empty_inventory_sequence=sequence+1,empty_inventory_revision=revision WHERE host_id='host-one'`); err != nil {
		t.Fatal(err)
	}
	if state := kvmMaintenanceFixture(t, second, host); !state.Ready || state.BootObserved || state.RebootObserved {
		t.Fatalf("legacy capacity update reused a boot observation: %+v", state)
	}
	call(second, "POST", window+"/finish", `"3"`, nil, 409, nil)
	observe(afterBoot)
	var finished kvm.HostMaintenanceWindow
	call(first, "POST", window+"/finish", `"3"`, nil, 200, &finished)
	call(second, "POST", window+"/finish", `"3"`, nil, 200, nil)
	if finished.FinishedAt == nil || finished.FinishBootIDSHA256 == nil || *finished.FinishBootIDSHA256 != after ||
		finished.ArmedBootIDSHA256 == nil || *finished.ArmedBootIDSHA256 != early || finished.RebootArmedAt == nil ||
		finished.FinishInventory == nil || !finished.FinishInventory.After(*finished.RebootArmedAt) {
		t.Fatalf("completion did not retain evidence from the new boot: %+v", finished)
	}
	if state := kvmMaintenanceFixture(t, second, host); state.ActiveMaintenance != "" || !state.Draining || state.Revision != 4 {
		t.Fatalf("maintenance completion did not keep the host drained: %+v", state)
	}
}
