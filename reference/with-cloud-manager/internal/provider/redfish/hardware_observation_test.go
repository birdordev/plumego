package redfish

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

const observationServiceUUID = "badc0ffe-ee00-4477-81a2-dbbebc5fd006"
const observationSystemUUID = "ef98ba30-fcee-4200-9dc1-726ae3210069"
const observationSystem = "/redfish/v1/PhysicalSystems/fixture"
const observationManager = "/redfish/v1/Controllers/bmc"

func TestReadHardwareObservation(t *testing.T) {
	for _, tt := range []struct {
		name, fault  string
		want         provider.FailureKind
		boot         string
		bios         string
		linkScheme   string
		managerReads int32
	}{
		{name: "physical system observation", managerReads: 2},
		{name: "same-origin absolute references", linkScheme: "https://", managerReads: 2},
		{name: "same-origin authority references", linkScheme: "//", managerReads: 2},
		{name: "BIOS release date", bios: "P79 v1.45 (12/06/2017)", managerReads: 2},
		{name: "year first BIOS release date", bios: "P79 v1.45 (2017/12/06)", managerReads: 2},
		{name: "BIOS management path", bios: "3.2.1 (/redfish/v1/Systems)", want: provider.InvalidResponse, managerReads: 2},
		{name: "BIOS date with control character", bios: "3.2.1 (12/06/2017)\n", want: provider.InvalidResponse, managerReads: 2},
		{name: "oversize dated BIOS version", bios: strings.Repeat("v", 85) + " (12/06/2017)", want: provider.InvalidResponse, managerReads: 2},
		{name: "stable one-time PXE", fault: "boot-staged", boot: "once-pxe", managerReads: 2},
		{name: "boot override drift", fault: "boot-drift", want: provider.PreconditionFailed, managerReads: 1},
		{name: "firmware drift", fault: "firmware", want: provider.PreconditionFailed, managerReads: 2},
		{name: "protocol version drift", fault: "version", want: provider.PreconditionFailed, managerReads: 2},
		{name: "service replaced", fault: "service", want: provider.Unauthorized, managerReads: 2},
		{name: "physical system replaced", fault: "system", want: provider.PreconditionFailed, managerReads: 1},
		{name: "manager is linked to another system", fault: "other-system", want: provider.PreconditionFailed, managerReads: 1},
		{name: "manager impersonation", fault: "manager-self", want: provider.InvalidResponse, managerReads: 1},
		{name: "foreign management link", fault: "foreign", want: provider.InvalidResponse},
		{name: "same-origin account management link", fault: "account-service", want: provider.InvalidResponse},
		{name: "manager path traversal", fault: "traversal", want: provider.InvalidResponse},
		{name: "duplicate manager link", fault: "duplicate", want: provider.InvalidResponse},
		{name: "wrong project scope", fault: "region", want: provider.Unauthorized},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bios := tt.bios
			if bios == "" {
				bios = "4.15.0"
			}
			fixture := &hardwareObservationFixture{fault: tt.fault, bios: bios, linkScheme: tt.linkScheme}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fixture.serve(t, w, r)
			}))
			t.Cleanup(server.Close)
			const username = "readonly-observer"
			const password = "fixture-do-not-publish"
			cfg := Config{Endpoint: server.URL, UUID: observationServiceUUID, Site: "test-rack", User: username, Password: password}
			client, err := Connect(t.Context(), cfg, server.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := client.Close(t.Context()); err != nil {
					t.Error(err)
				}
			})
			scope := provider.Scope{Provider: provider.Redfish, RemoteIdentity: cfg.Identity(), Region: cfg.Site, Kind: provider.BareMetal}
			if tt.fault == "region" {
				scope.Region = "other-rack"
			}
			observed, err := client.ReadHardwareObservation(t.Context(), scope, observationSystemUUID)
			if fixture.managerReads.Load() != tt.managerReads {
				t.Errorf("manager read count = %d, want %d", fixture.managerReads.Load(), tt.managerReads)
			}
			if tt.want != "" {
				if !provider.IsFailure(err, tt.want) || observed.SystemUUID != "" {
					t.Fatalf("observation = %+v, %v, want %s", observed, err, tt.want)
				}
				if tt.fault == "region" && fixture.rootReads.Load() != 1 {
					t.Fatal("scope rejection unexpectedly reached the BMC")
				}
				return
			}
			if err != nil || observed.ServiceUUID != observationServiceUUID || observed.SystemUUID != observationSystemUUID || observed.RedfishVersion != "1.16.0" ||
				observed.BIOSVersion != bios || observed.PowerState != "off" || observed.BootOverride != tt.boot ||
				!slices.Equal(observed.BMCFirmware, []string{"7.1.12.0"}) {
				t.Fatalf("incomplete hardware observation: %+v %v", observed, err)
			}
			encoded, err := json.Marshal(observed)
			if err != nil || strings.Contains(string(encoded), "/redfish/") || strings.Contains(string(encoded), server.URL) ||
				strings.Contains(string(encoded), username) || strings.Contains(string(encoded), password) {
				t.Fatalf("observation disclosed private data: %s (%v)", encoded, err)
			}
		})
	}
}

type hardwareObservationFixture struct {
	fault        string
	bios         string
	linkScheme   string
	rootReads    atomic.Int32
	systemReads  atomic.Int32
	managerReads atomic.Int32
}

func (f *hardwareObservationFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	expectedAuth := r.URL.Path != rootPath
	username, password, authorized := r.BasicAuth()
	if r.Method != http.MethodGet || authorized != expectedAuth ||
		(authorized && (username != "readonly-observer" || password != "fixture-do-not-publish")) {
		t.Error("unexpected method or credential")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	authority := ""
	if f.linkScheme != "" {
		authority = f.linkScheme + r.Host
	}
	var data any
	switch r.URL.Path {
	case rootPath:
		count := f.rootReads.Add(1)
		version, id := "1.16.0", observationServiceUUID
		if count == 3 {
			switch f.fault {
			case "version":
				version = "1.17.0"
			case "service":
				id = observationSystemUUID
			}
		}
		data = hardwareRoot{
			serviceRoot: serviceRoot{UUID: id, Systems: link{ID: authority + "/redfish/v1/PhysicalSystems"}},
			Version:     version, Managers: link{ID: authority + "/redfish/v1/Controllers"},
		}
	case "/redfish/v1/PhysicalSystems":
		data = collection{Members: []link{{ID: authority + observationSystem}}, Count: new(1)}
	case observationSystem:
		count := f.systemReads.Add(1)
		id, paths := observationSystemUUID, []link{{ID: authority + observationManager}}
		if count == 2 && f.fault == "system" {
			id = observationServiceUUID
		}
		switch f.fault {
		case "foreign":
			paths[0].ID = "https://other.example" + observationManager
		case "account-service":
			paths[0].ID = "/redfish/v1/AccountService/Accounts/sample"
		case "traversal":
			paths[0].ID = "/redfish/v1/Controllers/%2e%2e/sample"
		case "duplicate":
			paths = append(paths, link{ID: observationManager + "/"})
		}
		machine := system{link: link{ID: authority + observationSystem}, UUID: id, Name: "fixture", Type: "Physical", Power: "Off", BIOS: f.bios}
		machine.Links.ManagedBy = paths
		switch f.fault {
		case "boot-staged":
			machine.Boot = bootOverride{Enabled: "Once", Target: "Pxe"}
		case "boot-drift":
			machine.Boot = bootOverride{Enabled: "Disabled"}
			if count == 2 {
				machine.Boot = bootOverride{Enabled: "Once", Target: "Pxe"}
			}
		}
		data = machine
	case observationManager:
		count := f.managerReads.Add(1)
		manager := managerDocument{link: link{ID: authority + observationManager}, Schema: "#Manager.v1_14_0.Manager", Kind: "BMC", Firmware: "7.1.12.0"}
		manager.Links.Servers = []link{{ID: authority + observationSystem}}
		switch {
		case f.fault == "other-system":
			manager.Links.Servers[0].ID += "-different"
		case f.fault == "manager-self":
			manager.ID += "-different"
		case f.fault == "firmware" && count == 2:
			manager.Firmware = "7.2.0.0"
		}
		data = manager
	default:
		t.Errorf("unexpected fixture route: %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err := json.NewEncoder(w).Encode(data); err != nil {
		t.Error(err)
	}
}
