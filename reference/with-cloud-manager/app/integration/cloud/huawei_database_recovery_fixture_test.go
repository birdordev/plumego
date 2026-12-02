package cloudtest

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/provider"
)

const (
	recoverySource = "97000000000040008000000000000001in01"
	recoveryTarget = "97000000000040008000000000000002in01"
	recoveryJob    = "f495fb34-54be-441e-a276-35198404a177"
	recoveryKeyID  = "1039c7c7-c365-446e-88fa-50f8a682afd7"
	recoveryVPC    = "70000000-0000-4000-8000-000000000012"
	recoverySubnet = "70000000-0000-4000-8000-000000000013"
	recoveryGroup  = "70000000-0000-4000-8000-000000000014"
	recoveryName   = "fixture-recovered"
)

type databaseRecoveryFixture struct {
	databaseFixture
	engine, nativeEngine, flavorEngine, version, completeVersion, timeZone, targetID string
	point                                                                            time.Time
	backupID                                                                         string
	placement                                                                        provider.DatabaseRecoveryPlacement
	mode, writes, reads                                                              atomic.Int32
}

func (f *databaseRecoveryFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.URL.Path == "/v3/auth/tokens" && f.huawei(t, w, r) {
		return
	}
	prefix := "/v3/" + fixtureHuaweiProject
	if r.Host != "rds."+f.region+".myhuaweicloud.com" || r.Header.Get("X-Auth-Token") != fixtureHuaweiIAM {
		t.Error("recovery request escaped its verified Huawei project")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/backups" && f.backupID != "" && q.Get("instance_id") == f.id:
		if id := q.Get("backup_id"); id != "" && id != f.backupID {
			t.Error("backup preflight used an unrelated ID")
		}
		status := "COMPLETED"
		if f.mode.Load() == 1 {
			status = "DELETING"
		}
		row := huaweiDatabaseBackupRecord{ID: f.backupID, Instance: f.id, Type: "manual", Status: status,
			Start: f.point.Add(-time.Minute).Format(time.RFC3339), End: f.point.Format(time.RFC3339), Engine: map[string]string{"type": f.nativeEngine, "version": f.version}}
		if f.engine == "postgresql" {
			minimum := 40
			if f.mode.Load() == 5 {
				minimum = 50
			}
			row.MinimumRestoreGiB = &minimum
		}
		if f.engine == "sqlserver" && f.mode.Load() == 5 {
			row.Databases = []map[string]string{{"name": "partial-backup"}}
		}
		testsupport.WriteJSON(t, w, map[string]any{"backups": []any{row}, "total_count": 1})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/instances/"+f.id+"/restore-time" && len(q) == 0:
		windows := []map[string]int64{{"start_time": f.point.Add(-time.Minute).UnixMilli(), "end_time": f.point.UnixMilli()},
			{"start_time": f.point.Add(time.Minute).UnixMilli(), "end_time": f.point.Add(2 * time.Minute).UnixMilli()}}
		if f.mode.Load() == 1 {
			windows = windows[1:]
		}
		testsupport.WriteJSON(t, w, map[string]any{"restore_time": windows})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/instances" && q.Get("limit") == "50" && q.Get("offset") == "0" &&
		(q.Get("id") == f.id || q.Get("id") == f.targetID):
		row := f.row(q.Get("id"))
		testsupport.WriteJSON(t, w, map[string]any{"total_count": 1, "instances": []any{row}})
	case r.Method == http.MethodPost && r.URL.Path == prefix+"/instances" && len(q) == 0:
		f.create(t, w, r)
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/flavors/"+f.flavorEngine && len(q) == 2 &&
		q.Get("version_name") == f.version && q.Get("spec_code") == f.placement.Flavor:
		status := "normal"
		if f.mode.Load() == 4 {
			status = "sellout"
		}
		testsupport.WriteJSON(t, w, map[string]any{"flavors": []any{map[string]any{
			"spec_code": f.placement.Flavor, "instance_mode": "single", "az_status": map[string]string{f.placement.Zone: status},
		}}})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/jobs" && len(q) == 1 && q.Get("id") == recoveryJob:
		f.reads.Add(1)
		id := f.targetID
		if f.mode.Load() == 2 && f.engine == "mysql" {
			id = f.id
		}
		testsupport.WriteJSON(t, w, map[string]any{"job": map[string]any{"id": recoveryJob, "status": "Completed",
			"instance": map[string]string{"id": id, "name": recoveryName}}})
	default:
		t.Errorf("unexpected recovery request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *databaseRecoveryFixture) row(id string) map[string]any {
	row := f.databaseRow(provider.HuaweiRDS, id, "source-instance", f.version, f.region)
	row["status"] = "ACTIVE"
	row["disk_encryption_id"] = recoveryKeyID
	row["volume"] = map[string]any{"size": 40, "type": f.placement.StorageType}
	row["type"] = "Ha"
	datastore := map[string]any{"type": f.nativeEngine, "version": f.version}
	row["datastore"] = datastore
	if f.completeVersion != "" {
		datastore["complete_version"] = f.completeVersion
	}
	if f.timeZone != "" {
		row["time_zone"] = f.timeZone
	}
	if id == f.targetID {
		row["name"], row["vpc_id"], row["subnet_id"], row["security_group_id"] = recoveryName, recoveryVPC, recoverySubnet, recoveryGroup
		row["flavor_ref"] = f.placement.Flavor
		row["type"] = "Single"
		row["charge_info"] = map[string]string{"charge_mode": "postPaid"}
		if f.mode.Load() == 2 {
			switch f.engine {
			case "postgresql":
				datastore["complete_version"] = "16.9"
			case "sqlserver":
				row["time_zone"] = "China Standard Time"
			}
		}
		row["volume"] = map[string]any{"size": f.placement.StorageGiB, "type": f.placement.StorageType}
		row["public_ips"] = []string{}
		row["nodes"] = []any{map[string]string{"availability_zone": f.placement.Zone}}
	}
	return row
}

func (f *databaseRecoveryFixture) create(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var got map[string]json.RawMessage
	fields := 10
	if f.engine == "sqlserver" {
		fields += 2
	}
	if err := json.NewDecoder(r.Body).Decode(&got); err != nil || len(got) != fields {
		t.Error("invalid recovery request body")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for key, want := range map[string]any{
		"name": recoveryName, "region": f.region, "vpc_id": recoveryVPC, "subnet_id": recoverySubnet, "security_group_id": recoveryGroup,
		"availability_zone": f.placement.Zone, "flavor_ref": f.placement.Flavor, "disk_encryption_id": recoveryKeyID,
	} {
		var value any
		if err := json.Unmarshal(got[key], &value); err != nil || value != want {
			t.Errorf("recovery payload did not pin %s", key)
		}
	}
	if f.engine == "sqlserver" {
		var native struct{ Type, Version string }
		var zone string
		if json.Unmarshal(got["datastore"], &native) != nil || native.Type != "SQLServer" || native.Version != f.version ||
			json.Unmarshal(got["time_zone"], &zone) != nil || zone != f.timeZone {
			t.Error("recovery payload did not preserve the SQL Server version and timezone")
		}
	}
	var point struct {
		Source string `json:"instance_id"`
		Type   string
		Time   *int64 `json:"restore_time"`
		Backup string `json:"backup_id"`
	}
	var volume struct {
		Type string
		Size int
	}
	if json.Unmarshal(got["restore_point"], &point) != nil || json.Unmarshal(got["volume"], &volume) != nil ||
		point.Source != f.id ||
		volume.Type != f.placement.StorageType || volume.Size != f.placement.StorageGiB {
		t.Error("recovery payload lost its approved restore point or disk settings")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.backupID != "" {
		if point.Type != "backup" || point.Backup != f.backupID || point.Time != nil {
			t.Error("recovery did not dispatch the approved backup ID")
		}
	} else if point.Type != "timestamp" || point.Time == nil || *point.Time != f.point.UnixMilli() || point.Backup != "" {
		t.Error("recovery did not dispatch the approved timestamp")
	}
	f.writes.Add(1)
	if f.mode.Load() == 3 {
		connection, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		if err := connection.Close(); err != nil {
			t.Error(err)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	testsupport.WriteJSON(t, w, map[string]any{"job_id": recoveryJob,
		"instance": map[string]string{"id": f.targetID, "name": recoveryName, "status": "BUILD"}})
}
