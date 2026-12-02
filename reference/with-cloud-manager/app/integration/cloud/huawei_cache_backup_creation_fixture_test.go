package cloudtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sync/atomic"
	"testing"
	"time"
)

type nativeCacheBackup struct {
	ID, Marker string
	Created    time.Time
}

type huaweiCacheBackupCreationFixture struct {
	*cacheRenameFixture
	writes    atomic.Int32
	last      atomic.Pointer[nativeCacheBackup]
	single    atomic.Bool
	dropReply atomic.Bool
	ambiguous atomic.Bool
}

var fixtureCacheBackupMarker = regexp.MustCompile(`^cmp-backup-[A-Z2-7]{26}$`)

func (f *huaweiCacheBackupCreationFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.URL.Path == "/v3/auth/tokens" && f.huawei(t, w, r) {
		return
	}
	base := "/v2/" + fixtureHuaweiProject + "/instances/" + f.id
	if r.Host != "dcs."+f.region+".myhuaweicloud.com" || r.Header.Get("X-Auth-Token") != fixtureHuaweiIAM {
		t.Error("unexpected cache backup endpoint identity")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == base:
		mode := "ha"
		if f.single.Load() {
			mode = "single"
		}
		writeCacheBackupFixtureJSON(t, w, map[string]any{
			"instance_id": f.id, "project_id": fixtureHuaweiProject, "engine": "Redis", "status": "RUNNING", "cache_mode": mode,
		})
	case r.Method == http.MethodPost && r.URL.Path == base+"/backups":
		var payload struct {
			Remark string `json:"remark"`
			Format string `json:"backup_format"`
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || !fixtureCacheBackupMarker.MatchString(payload.Remark) ||
			payload.Format != "rdb" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("invalid Huawei backup request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		id := fmt.Sprintf("97000000-0000-4000-8000-%012d", f.writes.Add(1))
		f.last.Store(&nativeCacheBackup{ID: id, Marker: payload.Remark, Created: time.Now().UTC()})
		if f.dropReply.Load() {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		writeCacheBackupFixtureJSON(t, w, map[string]string{"backup_id": id})
	case r.Method == http.MethodGet && r.URL.Path == base+"/backups":
		params := r.URL.Query()
		if params.Get("limit") != "100" || params.Get("offset") != "0" || len(params.Get("begin_time")) != 14 || len(params.Get("end_time")) != 14 {
			t.Error("missing readback bounds")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		row := f.last.Load()
		if row == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		record := func(id string) map[string]string {
			return map[string]string{"backup_id": id, "instance_id": f.id, "backup_type": "manual", "backup_format": "rdb",
				"status": "succeed", "created_at": row.Created.Format(time.RFC3339Nano), "remark": row.Marker, "is_support_restore": "TRUE"}
		}
		rows := []map[string]string{record(row.ID)}
		if f.ambiguous.Load() {
			rows = append(rows, record("97000000-0000-4000-9000-000000000001"))
		}
		writeCacheBackupFixtureJSON(t, w, map[string]any{"total_num": len(rows), "backup_record_response": rows})
	default:
		t.Errorf("unexpected cache backup request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func writeCacheBackupFixtureJSON(t *testing.T, w http.ResponseWriter, body any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Error(err)
	}
}
