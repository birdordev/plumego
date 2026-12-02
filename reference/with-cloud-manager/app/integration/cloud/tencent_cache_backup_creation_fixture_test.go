package cloudtest

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

const tencentFixtureBackupTask = int64(9007199254741001)
const tencentFixtureBackupID = "165706342-5832225-1641692389"

type tencentCacheBackupCreationFixture struct {
	*cacheRenameFixture
	last           atomic.Pointer[nativeCacheBackup]
	backupWrites   atomic.Int32
	taskReads      atomic.Int32
	secondPages    atomic.Int32
	wrongTask      atomic.Bool
	loseReceipt    atomic.Bool
	duplicateMatch atomic.Bool
}

func (f *tencentCacheBackupCreationFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	action := r.Header.Get("X-TC-Action")
	switch action {
	case "ManualBackupInstance", "DescribeInstanceBackups", "DescribeTaskInfo":
	default:
		f.serveRenameRead(t, w, r)
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil || r.Method != http.MethodPost || r.Host != "redis.tencentcloudapi.com" || r.URL.RequestURI() != "/" ||
		r.Header.Get("X-TC-Region") != f.region || r.Header.Get("X-TC-Version") != "2018-04-12" ||
		r.Header.Get("X-TC-Token") != fixtureLaunchSession || !validFixtureTencentSignature(r, data, fixtureLaunchKey, fixtureLaunchSecret) {
		t.Errorf("invalid Tencent backup signature or scope for %s", action)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var response any
	var valid bool
	switch action {
	case "ManualBackupInstance":
		response, valid = f.writeBackup(data)
	case "DescribeTaskInfo":
		response, valid = f.readTask(data)
	case "DescribeInstanceBackups":
		response, valid = f.readBackups(data)
	}
	if !valid {
		t.Errorf("invalid Tencent backup request for %s", action)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeCacheBackupFixtureJSON(t, w, map[string]any{"Response": response})
}

func (f *tencentCacheBackupCreationFixture) writeBackup(data []byte) (any, bool) {
	var body map[string]string
	if json.Unmarshal(data, &body) != nil || len(body) != 2 || body["InstanceId"] != f.id || !fixtureCacheBackupMarker.MatchString(body["Remark"]) {
		return nil, false
	}
	f.backupWrites.Add(1)
	f.last.Store(&nativeCacheBackup{ID: tencentFixtureBackupID, Marker: body["Remark"], Created: time.Now()})
	if f.loseReceipt.Load() {
		panic(http.ErrAbortHandler)
	}
	return map[string]int64{"TaskId": tencentFixtureBackupTask}, true
}

func (f *tencentCacheBackupCreationFixture) readTask(data []byte) (any, bool) {
	var body map[string]int64
	last := f.last.Load()
	if json.Unmarshal(data, &body) != nil || len(body) != 1 || body["TaskId"] != tencentFixtureBackupTask || last == nil {
		return nil, false
	}
	f.taskReads.Add(1)
	id := f.id
	if f.wrongTask.Load() {
		id = "crs-unrelated"
	}
	return map[string]string{"InstanceId": id, "Status": "succeed", "StartTime": tencentBackupFixtureTime(last.Created)}, true
}

func (f *tencentCacheBackupCreationFixture) readBackups(data []byte) (any, bool) {
	var body struct {
		InstanceId, BeginTime, EndTime string
		Offset, Limit                  int
		Status                         []int
	}
	last := f.last.Load()
	if json.Unmarshal(data, &body) != nil || last == nil || body.InstanceId != f.id || body.Limit != 100 ||
		len(body.Status) != 2 || body.Status[0] != 1 || body.Status[1] != 2 ||
		body.BeginTime > tencentBackupFixtureTime(last.Created) || body.EndTime < tencentBackupFixtureTime(last.Created) {
		return nil, false
	}
	rows := make([]map[string]any, 0, body.Limit)
	switch body.Offset {
	case 0:
		for i := range body.Limit {
			rows = append(rows, f.backupRow(last, "unrelated-"+strconv.Itoa(i), "unrelated"))
		}
		if f.duplicateMatch.Load() {
			rows[0] = f.backupRow(last, "duplicate-marker", last.Marker)
		}
	case 100:
		f.secondPages.Add(1)
		rows = append(rows, f.backupRow(last, last.ID, last.Marker))
	default:
		return nil, false
	}
	return map[string]any{"BackupSet": rows, "TotalCount": 101}, true
}

func (f *tencentCacheBackupCreationFixture) backupRow(last *nativeCacheBackup, id, marker string) map[string]any {
	return map[string]any{"InstanceId": f.id, "Region": f.region, "BackupId": id, "BackupType": "0",
		"Status": 2, "Locked": 0, "FileType": "RDB-Redis 6.2", "Remark": marker,
		"StartTime": tencentBackupFixtureTime(last.Created), "EndTime": tencentBackupFixtureTime(last.Created),
		"ExpireTime": tencentBackupFixtureTime(last.Created.Add(7 * 24 * time.Hour))}
}

func tencentBackupFixtureTime(value time.Time) string {
	return value.In(time.FixedZone("UTC+8", 8*60*60)).Format(time.DateTime)
}
