package cloudtest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

const huaweiRestoreBackupID = "70000000-0000-4000-8000-000000000042"
const huaweiRestoreTargetID = "70000000-0000-4000-8000-000000000052"
const huaweiRestoreTaskID = "8aa6999e71cb638b0171f485f5266ef0"
const huaweiRestoreTargetName = "isolated-huawei-cache"
const huaweiRestorePassword = "RestoreFixture!234"
const huaweiRestoreAccessIP = "10.44.5.11"

type huaweiCacheRecoveryFixture struct {
	cacheFixture
	placement   provider.CacheRecoveryPlacement
	marker      atomic.Pointer[string]
	writes      atomic.Int32
	hasData     atomic.Bool
	sslEnabled  atomic.Bool
	dropReply   atomic.Bool
	badReadback atomic.Bool
	pending     atomic.Bool
}

func (f *huaweiCacheRecoveryFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.URL.Path == "/v3/auth/tokens" && f.huawei(t, w, r) {
		return
	}
	service := "dcs"
	if strings.HasPrefix(r.URL.Path, "/V1.0/") {
		service = "ces"
	}
	if r.Host != service+"."+f.region+".myhuaweicloud.com" || r.Header.Get("X-Auth-Token") != fixtureHuaweiIAM {
		t.Error("cache restore crossed the enrolled IAM scope")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if service == "ces" && r.Method == http.MethodGet && r.URL.Path == "/V1.0/"+fixtureHuaweiProject+"/metric-data" {
		writeCacheBackupFixtureJSON(t, w, f.metric(t, r))
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/v2/"+fixtureHuaweiProject)
	var data any
	switch {
	case r.Method == http.MethodGet && path == "/instances/"+f.id:
		data = f.instance(false)
	case r.Method == http.MethodGet && path == "/instances/"+huaweiRestoreTargetID:
		data = f.instance(true)
	case r.Method == http.MethodGet && path == "/instances/"+huaweiRestoreTargetID+"/ssl":
		if !f.sslEnabled.Load() {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		data = map[string]any{"enabled": true}
	case r.Method == http.MethodGet && path == "/instance/"+huaweiRestoreTargetID+"/whitelist":
		data = map[string]any{"instance_id": huaweiRestoreTargetID, "enable_whitelist": true,
			"whitelist": []map[string]any{{"group_name": "isolated", "ip_list": []string{huaweiRestoreAccessIP + "/32"}}}}
	case r.Method == http.MethodGet && path == "/instances/"+f.id+"/backups":
		now := time.Now().UTC()
		data = map[string]any{"total_num": 1, "backup_record_response": []map[string]any{{
			"instance_id": f.id, "backup_id": huaweiRestoreBackupID, "backup_type": "manual", "backup_format": "rdb",
			"status": "succeed", "is_support_restore": "TRUE", "size": 1024, "created_at": now.Add(-time.Hour).Format(time.RFC3339),
			"updated_at": now.Add(-59 * time.Minute).Format(time.RFC3339),
		}}}
	case r.Method == http.MethodPost && path == "/migration-task":
		data = f.submit(t, r)
	case r.Method == http.MethodGet && path == "/migration-tasks":
		data = f.list(t, r)
	case r.Method == http.MethodGet && path == "/migration-task/"+huaweiRestoreTaskID:
		data = f.detail()
	}
	if data == nil {
		t.Errorf("unexpected Huawei recovery call %s %s", r.Method, path)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeCacheBackupFixtureJSON(t, w, data)
}

func (f *huaweiCacheRecoveryFixture) instance(target bool) any {
	row := map[string]any{"instance_id": f.id, "project_id": fixtureHuaweiProject, "status": "RUNNING", "engine": "Redis",
		"engine_version": "6.0", "cache_mode": "ha", "product_type": "generic", "max_memory": 128, "db_number": 16,
		"vpc_id": f.network(), "name": "original-name"}
	if target {
		row["instance_id"], row["name"], row["max_memory"] = huaweiRestoreTargetID, huaweiRestoreTargetName, 256
		row["vpc_id"], row["subnet_id"], row["az_codes"] = f.placement.VPC, f.placement.Subnet, []string{f.placement.Zone}
		row["features"], row["no_password_access"] = map[string]bool{"support_ssl": true}, "false"
		row["domain_name_info"], row["ip"] = map[string]bool{"support_public_resolve": false}, "10.44.5.7"
		row["created_at"] = time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
		row["tags"] = []map[string]string{{"key": "plumego-cmp-cache-import", "value": "isolated"}}
	}
	return row
}

func (f *huaweiCacheRecoveryFixture) metric(t *testing.T, r *http.Request) any {
	t.Helper()
	q := r.URL.Query()
	end, err := strconv.ParseInt(q.Get("to"), 10, 64)
	if err != nil || q.Get("namespace") != "SYS.DCS" || q.Get("metric_name") != "keys" ||
		q.Get("dim.0") != "dcs_instance_id,"+huaweiRestoreTargetID || q.Get("period") != "1" || q.Get("filter") != "average" {
		t.Error("metric query used the wrong target or time window")
		return nil
	}
	var count int
	if f.hasData.Load() {
		count = 3
	}
	return map[string]any{"metric_name": "keys", "datapoints": []map[string]any{
		{"timestamp": end - 100000, "average": 0}, {"timestamp": end - 40000, "average": count},
	}}
}

func (f *huaweiCacheRecoveryFixture) submit(t *testing.T, r *http.Request) any {
	t.Helper()
	var input struct {
		Name   string `json:"task_name"`
		Kind   string `json:"migration_type"`
		Method string `json:"migration_method"`
		Backup struct {
			Source string `json:"file_source"`
			ID     string `json:"backup_id"`
			Bucket string `json:"bucket_name"`
		} `json:"backup_files"`
		Source struct{ ID, Name, Password string } `json:"source_instance"`
		Target struct{ ID, Name, Password string } `json:"target_instance"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || r.URL.RawQuery != "" ||
		!strings.HasPrefix(input.Name, "cmp-import-") || len(input.Name) != 51 ||
		input.Kind != "backupfile_import" || input.Method != "full_amount_migration" ||
		input.Backup.Source != "backup_record" || input.Backup.ID != huaweiRestoreBackupID || input.Backup.Bucket != "" ||
		input.Source.ID != f.id || input.Source.Password != "" ||
		input.Target.ID != huaweiRestoreTargetID || input.Target.Name != huaweiRestoreTargetName || input.Target.Password != huaweiRestorePassword {
		t.Error("backup import request did not bind the approved source, backup and isolated target")
		return nil
	}
	f.writes.Add(1)
	f.marker.Store(&input.Name)
	if f.dropReply.Load() {
		panic(http.ErrAbortHandler)
	}
	return map[string]string{"id": huaweiRestoreTaskID, "name": input.Name, "status": "MIGRATING"}
}

func (f *huaweiCacheRecoveryFixture) list(t *testing.T, r *http.Request) any {
	t.Helper()
	q := r.URL.Query()
	if q.Get("offset") != "0" || q.Get("limit") != "100" || !strings.HasPrefix(q.Get("name"), "cmp-import-") {
		t.Error("invalid scoped task lookup")
		return nil
	}
	rows := []map[string]string{}
	if marker := f.marker.Load(); marker != nil && *marker == q.Get("name") {
		rows = append(rows, map[string]string{"task_id": huaweiRestoreTaskID, "task_name": *marker, "source_instance_id": f.id,
			"target_instance_id": huaweiRestoreTargetID, "migration_type": "backupfile_import", "migration_method": "full_amount_migration"})
	}
	return map[string]any{"count": len(rows), "migration_tasks": rows}
}

func (f *huaweiCacheRecoveryFixture) detail() any {
	marker := f.marker.Load()
	if marker == nil {
		return nil
	}
	backup, status := huaweiRestoreBackupID, "SUCCESS"
	if f.pending.Swap(false) {
		status = "MIGRATING"
	} else if f.badReadback.Load() {
		backup = "70000000-0000-4000-8000-000000000099"
	}
	return map[string]any{"task_id": huaweiRestoreTaskID, "task_name": *marker, "status": status,
		"migration_type": "backupfile_import", "migration_method": "full_amount_migration",
		"source_instance": map[string]string{"id": f.id}, "target_instance": map[string]string{"id": huaweiRestoreTargetID, "password": huaweiRestorePassword},
		"backup_files": map[string]string{"file_source": "backup_record", "backup_id": backup}}
}
