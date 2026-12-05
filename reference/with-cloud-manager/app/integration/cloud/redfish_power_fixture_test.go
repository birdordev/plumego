package cloudtest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
)

const powerBMC = "0fea9bd0-98bf-49a1-ad93-a98567937e16"
const powerSystem = "11112222-3333-4444-8666-777788889999"
const powerSystemPath = "/redfish/v1/Systems/fixture"
const powerActionInfoPath = powerSystemPath + "/ResetActionInfo"
const powerManagerPath = "/redfish/v1/Managers/fixture"

type redfishReadHook func(context.Context, string) error

type redfishPowerFixture struct {
	requests                       atomic.Int32
	on, drop, revoke, pending      atomic.Bool
	targetOverride                 atomic.Pointer[string]
	authorityLinks                 bool
	writes                         atomic.Int32
	pxeWrites                      atomic.Int32
	bootMode                       atomic.Int32
	weakETag, pxeConflict, dropPXE atomic.Bool
	asyncReceipt                   atomic.Bool
	revokeApproval                 func() error
	readHook                       atomic.Pointer[redfishReadHook]
}

func (f *redfishPowerFixture) changeDuringRead(db *sql.DB, operationID, path string, change func(context.Context) error) {
	var hook redfishReadHook
	hook = func(ctx context.Context, requestPath string) error {
		if requestPath != path {
			return nil
		}
		var armed bool
		if err := db.QueryRowContext(ctx, `SELECT status='applying' FROM cmp_instance_operations WHERE operation_id=$1`, operationID).Scan(&armed); err != nil {
			return err
		}
		if armed && f.readHook.CompareAndSwap(&hook, nil) {
			return change(ctx)
		}
		return nil
	}
	f.readHook.Store(&hook)
}

func (f *redfishPowerFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	w.Header().Set("Content-Type", "application/json")
	var origin, authority string
	if f.authorityLinks {
		authority = "//" + r.Host
		origin = "https:" + authority
	}
	if r.URL.Path == "/redfish/v1/" {
		if r.Header.Get("Authorization") != "" {
			t.Error("credentials sent before verification")
		}
		f.respond(t, w, map[string]any{"UUID": powerBMC, "RedfishVersion": "1.18.0",
			"Links":   map[string]any{"Sessions": map[string]string{"@odata.id": fixtureSessionCollection}},
			"Systems": map[string]string{"@odata.id": origin + "/redfish/v1/Systems"}, "Managers": map[string]string{"@odata.id": authority + "/redfish/v1/Managers"}})
		return
	}
	if user, pass, ok := r.BasicAuth(); !ok || pass != "fake-password" ||
		(user != "user" && (user != "reader" || r.Method != http.MethodGet)) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if hook := f.readHook.Load(); r.Method == http.MethodGet && hook != nil {
		if err := (*hook)(r.Context(), r.URL.Path); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
	switch r.URL.Path {
	case powerManagerPath:
		f.respond(t, w, map[string]any{"@odata.id": origin + powerManagerPath, "@odata.type": "#Manager.v1_20_0.Manager",
			"ManagerType": "BMC", "FirmwareVersion": "7.3.1", "Links": map[string]any{
				"ManagerForServers": []map[string]string{{"@odata.id": authority + powerSystemPath}},
			}})
	case "/redfish/v1/Systems":
		f.respond(t, w, map[string]any{"Members@odata.count": 1, "Members": []map[string]string{{"@odata.id": authority + powerSystemPath}}})
	case powerSystemPath:
		if r.Method == http.MethodPatch {
			f.patchPXE(t, w, r)
			return
		}
		if f.revoke.CompareAndSwap(true, false) {
			if err := f.revokeApproval(); err != nil {
				t.Error(err)
			}
		}
		power := "Off"
		if f.on.Load() {
			power = "On"
		}
		target := origin + powerSystemPath + "/Actions/ComputerSystem.Reset"
		if override := f.targetOverride.Load(); override != nil {
			target = *override
		}
		mode := f.bootMode.Load()
		enabled, targetKind := "Disabled", "None"
		switch mode {
		case 1:
			enabled, targetKind = "Once", "Pxe"
		case 2:
			enabled, targetKind = "Continuous", "Hdd"
		}
		etag := fmt.Sprintf(`"boot-%d"`, mode)
		if f.weakETag.Load() {
			etag = "W/" + etag
		}
		w.Header().Set("ETag", etag)
		f.respond(t, w, map[string]any{"Boot": map[string]any{"BootSourceOverrideEnabled": enabled, "BootSourceOverrideTarget": targetKind,
			"BootSourceOverrideTarget@Redfish.AllowableValues": []string{"Hdd", "Pxe"}}, "@odata.id": origin + powerSystemPath, "UUID": powerSystem, "Name": "server", "SystemType": "Physical", "PowerState": power,
			"BiosVersion": "2.5.1", "Links": map[string]any{"ManagedBy": []map[string]string{{"@odata.id": authority + powerManagerPath}}},
			"Actions": map[string]any{"#ComputerSystem.Reset": map[string]string{"target": target, "@Redfish.ActionInfo": authority + powerActionInfoPath}}})
	case powerActionInfoPath:
		f.respond(t, w, map[string]any{"Parameters": []map[string]any{{"Name": "ResetType", "AllowableValues": []string{"On", "GracefulShutdown"}}}})
	case powerSystemPath + "/Actions/ComputerSystem.Reset":
		var payload map[string]string
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload) != 1 {
			t.Error("invalid action request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch payload["ResetType"] {
		case "On":
			if !f.pending.Load() {
				f.on.Store(true)
				f.bootMode.CompareAndSwap(1, 0)
			}
		case "GracefulShutdown":
			f.on.Store(false)
		default:
			t.Error("unexpected reset type")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.writes.Add(1)
		if f.drop.CompareAndSwap(true, false) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
			return
		}
		f.writeReceipt(w)
	default:
		t.Errorf("unexpected Redfish target: %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (*redfishPowerFixture) respond(t *testing.T, w http.ResponseWriter, payload any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Error(err)
	}
}

func (f *redfishPowerFixture) patchPXE(t *testing.T, w http.ResponseWriter, r *http.Request) {
	mode := f.bootMode.Load()
	if r.Header.Get("If-Match") != fmt.Sprintf(`"boot-%d"`, mode) || f.on.Load() {
		t.Error("invalid PXE write preconditions")
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	var request map[string]map[string]string
	if json.NewDecoder(r.Body).Decode(&request) != nil || len(request) != 1 {
		t.Error("invalid PXE patch")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	boot := request["Boot"]
	f.pxeWrites.Add(1)
	if f.pxeConflict.Load() {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	switch {
	case mode == 0 && len(boot) == 2 && boot["BootSourceOverrideEnabled"] == "Once" && boot["BootSourceOverrideTarget"] == "Pxe":
		f.bootMode.Store(1)
	case mode == 1 && len(boot) == 1 && boot["BootSourceOverrideEnabled"] == "Disabled":
		f.bootMode.Store(0)
	default:
		t.Error("unexpected PXE patch")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.dropPXE.CompareAndSwap(true, false) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
		return
	}
	f.writeReceipt(w)
}

func (f *redfishPowerFixture) writeReceipt(w http.ResponseWriter) {
	if f.asyncReceipt.CompareAndSwap(true, false) {
		w.Header().Set("Retry-After", "120")
		w.Header().Set("Location", "/redfish/v1/TaskService/TaskMonitors/fixture")
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
