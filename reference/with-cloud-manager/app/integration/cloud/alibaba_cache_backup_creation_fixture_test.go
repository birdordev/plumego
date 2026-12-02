package cloudtest

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const alibabaBackupJobA = "9007199254741101"
const alibabaBackupJobB = "9007199254741102"
const alibabaBackupFileA = uint64(9107199254741201)
const alibabaBackupFileB = uint64(9107199254741202)
const alibabaBackupRequestID = "aaa11111-4567-4321-9123-112233445566"
const alibabaBackupDownloadURL = "https://invalid.example/fixture-private-file?ticket=fixture-private-ticket"

type alibabaCacheBackupCreationFixture struct {
	*cacheRenameFixture
	classic      bool
	standard     bool
	last         atomic.Pointer[time.Time]
	backupWrites atomic.Int32
	fileReads    atomic.Int32
	clusterReads atomic.Int32
	loseReceipt  atomic.Bool
	badEvidence  atomic.Bool
	jobs         []string
	serveFiles   func(http.ResponseWriter, *http.Request)
}

func (f *alibabaCacheBackupCreationFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Host == "sts.aliyuncs.com" && f.alibaba(t, w, r) {
		return
	}
	if r.Header.Get("X-ACS-Action") == "DescribeInstances" {
		id, offset, valid := f.request(r)
		if valid && id == f.id && offset == 0 {
			row := f.row(0, false)
			row["ArchitectureType"], row["ComputingType"] = "cluster", "Ecs"
			if f.classic {
				row["ComputingType"] = "Machine"
			}
			if f.standard {
				row["ArchitectureType"] = "standard"
			}
			f.writePage(t, w, 0, 1, []map[string]any{row})
			return
		}
	}
	if r.Method != http.MethodPost || r.Host != "r-kvstore."+f.region+".aliyuncs.com" || r.URL.Path != "/" ||
		r.Header.Get("X-ACS-Version") != "2015-01-01" || r.Header.Get("X-ACS-Security-Token") != fixtureLaunchSession ||
		!validFixtureAlibabaSignature(r, fixtureLaunchKey, fixtureLaunchSecret) {
		t.Error("invalid signature or scope on Alibaba cache backup request")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	query := r.URL.Query()
	var response any
	var valid bool
	switch r.Header.Get("X-ACS-Action") {
	case "CreateBackup":
		response, valid = f.create(query)
	case "DescribeBackups":
		if f.serveFiles != nil {
			f.serveFiles(w, r)
			return
		}
		response, valid = f.describeFiles(query)
	case "DescribeClusterBackupList":
		response, valid = f.describeCluster(query)
	}
	if !valid {
		t.Errorf("invalid %s request", r.Header.Get("X-ACS-Action"))
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeCacheBackupFixtureJSON(t, w, response)
}

func (f *alibabaCacheBackupCreationFixture) create(query url.Values) (any, bool) {
	if len(query) != 1 || query.Get("InstanceId") != f.id {
		return nil, false
	}
	f.backupWrites.Add(1)
	stamp := time.Now().UTC().Truncate(time.Second)
	f.last.Store(&stamp)
	if f.loseReceipt.Load() {
		panic(http.ErrAbortHandler)
	}
	jobs := alibabaBackupJobA
	if f.classic {
		jobs = `"` + alibabaBackupJobA + `,` + alibabaBackupJobB + `"`
	}
	if len(f.jobs) != 0 {
		jobs = strings.Join(f.jobs, ",")
	}
	return map[string]string{"BackupJobID": jobs, "RequestId": alibabaBackupRequestID}, true
}

func (f *alibabaCacheBackupCreationFixture) validObservationParams(query url.Values) bool {
	start, end := query.Get("StartTime"), query.Get("EndTime")
	stamp := f.last.Load()
	return len(query) == 7 && stamp != nil && query.Get("InstanceId") == f.id && query.Get("RegionId") == f.region &&
		query.Get("PageNumber") == "1" && query.Get("PageSize") == "100" && start < end &&
		stamp.Format("2006-01-02T15:04Z") >= start && stamp.Format("2006-01-02T15:04Z") <= end
}

func (f *alibabaCacheBackupCreationFixture) describeFiles(query url.Values) (any, bool) {
	job := query.Get("BackupJobId")
	if !f.validObservationParams(query) || (job != alibabaBackupJobA && (!f.classic || job != alibabaBackupJobB)) {
		return nil, false
	}
	f.fileReads.Add(1)
	files := []map[string]any{f.file(alibabaBackupFileA, job, "db-0")}
	if job == alibabaBackupJobB {
		files[0] = f.file(alibabaBackupFileB, job, "db-1")
		if f.badEvidence.Load() {
			files[0] = f.file(alibabaBackupFileB, alibabaBackupJobA, "db-1")
		}
	} else if f.standard {
		files[0]["NodeInstanceId"] = f.id
		if f.badEvidence.Load() {
			files[0]["NodeInstanceId"] = "r-unrelated"
		}
	} else if !f.classic {
		files = append(files, f.file(alibabaBackupFileB, job, "db-1"))
	}
	return map[string]any{"PageNumber": 1, "PageSize": 100, "TotalCount": len(files), "Backups": map[string]any{"Backup": files}}, true
}

func (f *alibabaCacheBackupCreationFixture) file(id uint64, job, node string) map[string]any {
	stamp := f.last.Load()
	jobID, _ := strconv.ParseUint(job, 10, 64)
	return map[string]any{"BackupId": id, "BackupJobID": jobID, "NodeInstanceId": f.id + "-" + node,
		"BackupMode": "Manual", "BackupStatus": "Success", "BackupDBNames": "all", "BackupType": "FullBackup",
		"BackupStartTime": stamp.Format(time.RFC3339), "BackupEndTime": stamp.Format(time.RFC3339),
		"ExpectExpireTime": stamp.Add(7 * 24 * time.Hour).Format("2006-01-02T15:04Z"), "BackupDownloadURL": alibabaBackupDownloadURL}
}

func (f *alibabaCacheBackupCreationFixture) describeCluster(query url.Values) (any, bool) {
	if f.classic || f.standard || !f.validObservationParams(query) || query.Get("NoShardBackup") != "False" {
		return nil, false
	}
	f.clusterReads.Add(1)
	files := []map[string]string{
		{"BackupId": strconv.FormatUint(alibabaBackupFileA, 10), "InstanceName": f.id + "-db-0", "IsAvail": "1", "BackupStatus": "OK"},
		{"BackupId": strconv.FormatUint(alibabaBackupFileB, 10), "InstanceName": f.id + "-db-1", "IsAvail": "1", "BackupStatus": "OK"},
	}
	if f.badEvidence.Load() {
		files = files[:1]
	}
	stamp := f.last.Load().Format(time.RFC3339)
	return map[string]any{"PageNumber": 1, "PageSize": 100, "ClusterBackups": []map[string]any{{
		"ClusterBackupId": "cb-fixture", "ClusterBackupStatus": "OK", "ClusterBackupMode": "Manual", "IsAvail": 1,
		"ClusterBackupStartTime": stamp, "ClusterBackupEndTime": stamp, "Backups": files,
	}}}, true
}
