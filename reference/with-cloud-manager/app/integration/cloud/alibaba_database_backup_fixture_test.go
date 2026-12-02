package cloudtest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
)

const (
	alibabaBackupObserved = iota
	alibabaBackupReplica
	alibabaBackupWrongJob
	alibabaBackupWrongSet
	alibabaBackupLostReply
)

const alibabaDatabaseBackupRequest = "20D5F5E6-448A-411B-BC1C-3D71164DB6EC"

type alibabaDatabaseBackupFixture struct {
	vpcCreationFixture
	engine, instance, storage, method string
	mode, writes, jobReads, setReads  atomic.Int32
	pendingOnce                       atomic.Bool
}

func (f *alibabaDatabaseBackupFixture) jobID() string {
	return strconv.FormatInt(9007199254740992+int64(f.writes.Load()), 10)
}

func (f *alibabaDatabaseBackupFixture) backupID() string {
	return strconv.FormatInt(9223372036854775790+int64(f.writes.Load()), 10)
}

func (f *alibabaDatabaseBackupFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Host == "sts.aliyuncs.com" && f.alibaba(t, w, r) {
		return
	}
	if r.Method != http.MethodPost || r.Host != "rds.aliyuncs.com" || r.Header.Get("X-ACS-Version") != "2014-08-15" ||
		r.Header.Get("X-ACS-Security-Token") != fixtureLaunchSession || !validFixtureAlibabaSignature(r, fixtureLaunchKey, fixtureLaunchSecret) {
		t.Error("RDS backup request escaped its signed scope")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	if q.Get("DBInstanceId") != f.instance {
		t.Error("backup request targeted a different instance")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch r.Header.Get("X-ACS-Action") {
	case "DescribeDBInstanceAttribute":
		role := "Primary"
		if f.mode.Load() == alibabaBackupReplica {
			role = "Readonly"
		}
		instance := map[string]string{"DBInstanceId": f.instance, "RegionId": f.region, "Engine": f.engine,
			"DBInstanceStatus": "Running", "DBInstanceType": role, "DBInstanceStorageType": f.storage}
		testsupport.WriteJSON(t, w, map[string]any{"Items": map[string]any{"DBInstanceAttribute": []any{instance}}})
	case "CreateBackup":
		if !f.validCreateBackup(q) {
			t.Error("RDS did not receive the whole-instance backup method")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.writes.Add(1)
		if f.mode.Load() == alibabaBackupLostReply {
			panic(http.ErrAbortHandler)
		}
		testsupport.WriteJSON(t, w, map[string]any{"BackupJobId": f.jobID(), "RequestId": alibabaDatabaseBackupRequest})
	case "DescribeBackupTasks":
		f.observeJob(t, w, q)
	case "DescribeBackups":
		f.observeBackupSet(t, w, q)
	default:
		t.Errorf("unexpected RDS action %q", r.Header.Get("X-ACS-Action"))
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *alibabaDatabaseBackupFixture) validCreateBackup(query url.Values) bool {
	if f.engine == "sqlserver" && f.method == "Physical" {
		return len(query) == 4 && query.Get("BackupMethod") == "Physical" &&
			query.Get("BackupType") == "FullBackup" && query.Get("BackupStrategy") == "instance"
	}
	if f.engine == "mariadb" {
		return len(query) == 2 && query.Get("BackupMethod") == "Physical"
	}
	return len(query) == 2 && query.Get("BackupMethod") == f.method
}

func (f *alibabaDatabaseBackupFixture) observeJob(t *testing.T, w http.ResponseWriter, q url.Values) {
	t.Helper()
	if len(q) != 3 || q.Get("BackupJobId") != f.jobID() || q.Get("BackupMode") != "Manual" {
		t.Error("job lookup lost the exact task ID or manual mode")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.jobReads.Add(1)
	id, status, backup := f.jobID(), "Finished", f.backupID()
	if f.mode.Load() == alibabaBackupWrongJob {
		id = "40002"
	}
	if f.pendingOnce.CompareAndSwap(true, false) {
		status, backup = "Uploading", ""
	}
	job := map[string]any{"BackupJobId": json.Number(id), "BackupId": backup, "DBInstanceId": f.instance,
		"JobMode": "Manual", "TaskAction": "NormalBackupTask", "BackupStatus": status}
	testsupport.WriteJSON(t, w, map[string]any{"Items": map[string]any{"BackupJob": []any{job}}})
}

func (f *alibabaDatabaseBackupFixture) observeBackupSet(t *testing.T, w http.ResponseWriter, q url.Values) {
	t.Helper()
	const minute = "2006-01-02T15:04Z"
	begin, beginErr := time.Parse(minute, q.Get("StartTime"))
	end, endErr := time.Parse(minute, q.Get("EndTime"))
	if len(q) != 7 || q.Get("BackupId") != f.backupID() || q.Get("BackupMode") != "Manual" ||
		q.Get("PageNumber") != "1" || q.Get("PageSize") != "30" || beginErr != nil || endErr != nil || !end.After(begin) {
		t.Error("backup lookup lost the exact backup set ID or time range")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.setReads.Add(1)
	id, method, kind := f.backupID(), f.method, "FullBackup"
	if f.mode.Load() == alibabaBackupWrongSet {
		switch f.engine {
		case "sqlserver":
			kind = "IncrementalBackup"
		case "mariadb":
			method = "Physical"
		default:
			id = "50123"
		}
	}
	stamp := time.Now().UTC().Format(time.RFC3339)
	backup := map[string]any{"BackupId": id, "DBInstanceId": f.instance, "Engine": f.engine,
		"BackupMode": "Manual", "BackupType": kind, "BackupMethod": method, "BackupStatus": "Success",
		"IsAvail": 1, "BackupStartTime": stamp, "BackupEndTime": stamp}
	testsupport.WriteJSON(t, w, map[string]any{"Items": map[string]any{"Backup": []any{backup}},
		"PageNumber": "1", "PageRecordCount": "1", "TotalRecordCount": "1"})
}
