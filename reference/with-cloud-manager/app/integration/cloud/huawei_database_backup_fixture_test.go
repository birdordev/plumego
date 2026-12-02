package cloudtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
)

type huaweiDatabaseBackupRecord struct {
	MinimumRestoreGiB *int `json:"min_data_volume_capacity_for_restore,omitempty"`

	ID        string              `json:"id"`
	Name      string              `json:"name"`
	Instance  string              `json:"instance_id"`
	Type      string              `json:"type"`
	Status    string              `json:"status"`
	Start     string              `json:"begin_time"`
	End       string              `json:"end_time,omitempty"`
	Engine    map[string]string   `json:"datastore,omitempty"`
	Databases []map[string]string `json:"databases,omitempty"`
}

type huaweiDatabaseBackupFixture struct {
	vpcCreationFixture
	instance, engine string
	writes           atomic.Int32
	exact            atomic.Int32
	byName           atomic.Int32
	replica          atomic.Bool
	loseReply        atomic.Bool
	ambiguous        atomic.Bool
	partial          atomic.Bool
	last             atomic.Pointer[huaweiDatabaseBackupRecord]
}

var fixtureDatabaseBackupName = regexp.MustCompile(`^cmp-rds-[A-Z2-7]{26}$`)

func (f *huaweiDatabaseBackupFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Host == "iam.myhuaweicloud.com" && f.huawei(t, w, r) {
		return
	}
	if r.Host != "rds."+f.region+".myhuaweicloud.com" || r.Header.Get("X-Auth-Token") != fixtureHuaweiIAM {
		t.Error("database backup request escaped its IAM scope")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	base := "/v3/" + fixtureHuaweiProject
	switch {
	case r.Method == http.MethodGet && r.URL.Path == base+"/instances" && r.URL.Query().Get("id") == f.instance:
		role := "Ha"
		if f.replica.Load() {
			role = "Replica"
		}
		instance := map[string]any{"id": f.instance, "region": f.region, "project_id": fixtureHuaweiProject,
			"type": role, "status": "ACTIVE", "name": "fixture-primary", "datastore": map[string]string{"type": f.engine}}
		testsupport.WriteJSON(t, w, map[string]any{"instances": []any{instance}, "total_count": 1})
	case r.Method == http.MethodPost && r.URL.Path == base+"/backups":
		f.submit(t, w, r)
	case r.Method == http.MethodGet && r.URL.Path == base+"/backups":
		f.observe(t, w, r)
	default:
		t.Errorf("unexpected RDS request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *huaweiDatabaseBackupFixture) submit(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var body map[string]string
	if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["instance_id"] != f.instance ||
		!fixtureDatabaseBackupName.MatchString(body["name"]) || r.Header.Get("Content-Type") != "application/json" || r.URL.RawQuery != "" {
		t.Error("database backup request was not a whole-instance backup")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	count := f.writes.Add(1)
	start := time.Now().UTC().Format(time.RFC3339)
	row := &huaweiDatabaseBackupRecord{ID: fmt.Sprintf("%032xbr%s", count, f.instance[len(f.instance)-2:]), Name: body["name"], Instance: f.instance, Type: "manual",
		Status: "COMPLETED", Start: start, End: start, Engine: map[string]string{"type": f.engine}}
	f.last.Store(row)
	if f.loseReply.Load() {
		panic(http.ErrAbortHandler)
	}
	receipt := *row
	receipt.Status, receipt.End, receipt.Engine = "BUILDING", "", nil
	testsupport.WriteJSON(t, w, map[string]any{"backup": receipt})
}

func (f *huaweiDatabaseBackupFixture) observe(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	p := r.URL.Query()
	row := f.last.Load()
	if row == nil || p.Get("instance_id") != f.instance || p.Get("backup_type") != "manual" ||
		p.Get("offset") != "0" || p.Get("limit") != "100" || p.Get("begin_time") == "" || p.Get("end_time") == "" {
		t.Error("backup evidence query did not fix the source and time range")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if id := p.Get("backup_id"); id != "" {
		if id != row.ID || f.loseReply.Load() {
			t.Error("backup query used a guessed or incorrect receipt")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.exact.Add(1)
	} else {
		f.byName.Add(1)
	}
	items := []huaweiDatabaseBackupRecord{*row}
	if f.partial.Load() {
		items[0].Databases = []map[string]string{{"name": "fixture-db"}}
	}
	if f.ambiguous.Load() {
		duplicate := *row
		duplicate.ID = "84000000000040008000000000000001br01"
		items = append(items, duplicate)
	}
	testsupport.WriteJSON(t, w, map[string]any{"backups": items, "total_count": len(items)})
}
