package cloudtest

import (
	"database/sql"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/provider/redfish"
)

const privateChassisSerial = "fixture-private-chassis-serial"

type chassisAlertObservation struct {
	fans, supplies, temperatures []string
	shared                       bool
}

func redfishChassisAlertFixture(t *testing.T, db *sql.DB, inventoryTemperature bool) func(chassisAlertObservation, int64) {
	t.Helper()
	const rack = "/redfish/v1/Chassis/Rack"
	const shared = "/redfish/v1/Chassis/Shared"
	const sensors = rack + "/Sensors"
	fixture := &redfishPowerFixture{}
	var observation atomic.Pointer[chassisAlertObservation]
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != powerSystemPath && r.URL.Path != rack && r.URL.Path != shared &&
			r.URL.Path != rack+"/Thermal" && r.URL.Path != rack+"/Power" &&
			r.URL.Path != sensors && !strings.HasPrefix(r.URL.Path, sensors+"/") {
			fixture.serve(t, w, r)
			return
		}
		if user, password, ok := r.BasicAuth(); r.Method != http.MethodGet || !ok || user != "reader" || password != "fake-password" {
			t.Error("机箱健康盘点收到意外请求")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		state := observation.Load()
		document := map[string]any{"@odata.id": r.URL.Path}
		link := func(path string) map[string]string { return map[string]string{"@odata.id": path} }
		switch r.URL.Path {
		case powerSystemPath:
			chassis := []map[string]string{link(rack)}
			if state.shared {
				chassis = append(chassis, link(shared))
			}
			document["Links"] = map[string]any{"Chassis": chassis}
			document["UUID"], document["Name"], document["SystemType"], document["PowerState"] = powerSystem, "Rack server", "Physical", "Off"
			document["Status"] = map[string]string{"HealthRollup": "OK"}
		case rack, shared:
			systems := []map[string]string{link(powerSystemPath)}
			if r.URL.Path == shared {
				systems = append(systems, link("/redfish/v1/Systems/Other"))
			}
			document["@odata.type"] = "#Chassis.v1_27_0.Chassis"
			document["Links"] = map[string]any{"ComputerSystems": systems}
			if state.fans != nil {
				document["Thermal"] = link(rack + "/Thermal")
			}
			if state.supplies != nil {
				document["Power"] = link(rack + "/Power")
			}
			if state.temperatures != nil {
				document["Sensors"] = link(sensors)
			}
		case rack + "/Thermal":
			document["@odata.type"] = "#Thermal.v1_7_3.Thermal"
			document["Fans"] = chassisAlertComponents(state.fans)
		case rack + "/Power":
			document["@odata.type"] = "#Power.v1_7_3.Power"
			document["PowerSupplies"] = chassisAlertComponents(state.supplies)
		case sensors:
			members := make([]map[string]string, len(state.temperatures))
			for i := range members {
				members[i] = link(sensors + "/" + strconv.Itoa(i))
			}
			document["@odata.type"], document["Members"], document["Members@odata.count"] = "#SensorCollection.SensorCollection", members, len(members)
		default:
			index, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, sensors+"/"))
			if err != nil || index < 0 || index >= len(state.temperatures) {
				http.NotFound(w, r)
				return
			}
			document["@odata.type"], document["SerialNumber"] = "#Sensor.v1_0_0.Sensor", privateChassisSerial
			if health := state.temperatures[index]; health != "unclassified" {
				document["ReadingType"], document["ReadingUnits"], document["Reading"] = "Temperature", "Cel", 87.4
				document["Status"] = map[string]string{"Health": health, "State": "Enabled"}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fixture.respond(t, w, document)
	}))
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "redfish-chassis.json")
	return func(state chassisAlertObservation, revision int64) {
		t.Helper()
		observation.Store(&state)
		saveWorkloadProfile(t, path, cloud.RedfishProfile{Ref: "private/rack-chassis", CredentialRevision: revision, Config: redfish.Config{
			Endpoint: server.URL, Site: "lab", UUID: powerBMC, User: "reader", Password: "fake-password",
			InventoryChassisHealth: true, InventoryChassisTemperature: inventoryTemperature,
			CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		}})
		if err := cloud.RunRedfish(t.Context(), db, []string{"scan-redfish", "lab", "rack", "lab", "bare-metal"}, path, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func chassisAlertComponents(health []string) []map[string]any {
	items := make([]map[string]any, 0, len(health))
	for i, reading := range health {
		status := map[string]string{"State": "Enabled"}
		if reading != "" {
			status["Health"] = reading
		}
		items = append(items, map[string]any{
			"MemberId": strconv.Itoa(i + 1), "SerialNumber": privateChassisSerial, "Status": status,
		})
	}
	return items
}
