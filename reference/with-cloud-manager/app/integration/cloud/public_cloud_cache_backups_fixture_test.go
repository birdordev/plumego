package cloudtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

type cacheBackupFixture struct {
	*cacheFixture
	cluster bool
	at      time.Time
	mode    atomic.Int32
}

func (f *cacheBackupFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	action := r.Header.Get("X-TC-Action") + r.Header.Get("X-ACS-Action")
	if f.vendor == provider.AlibabaECS && action == "DescribeInstances" && r.URL.Query().Has("InstanceIds") {
		id, offset, valid := f.request(r)
		if !valid || offset != 0 || id != f.id {
			t.Error("invalid Tair backup parent lookup")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		row := f.row(0, false)
		row["ComputingType"], row["ArchitectureType"] = "Machine", "standard"
		if f.cluster {
			row["ComputingType"], row["ArchitectureType"] = "Ecs", "cluster"
		}
		f.writePage(t, w, 0, 1, []map[string]any{row})
		return
	}
	if action != "DescribeInstanceBackups" && action != "DescribeBackups" && action != "DescribeClusterBackupList" && !strings.HasSuffix(r.URL.Path, "/backups") {
		f.cacheFixture.serve(t, w, r)
		return
	}
	offset, valid := f.pageRequest(r, action)
	if !valid || (offset != 0 && offset != 100) {
		t.Errorf("invalid signed cache backup page: %d", offset)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	mode := f.mode.Load()
	if mode == 1 && offset == 100 {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	total := 101
	if mode == 3 {
		total = 0
		if f.vendor == provider.HuaweiECS {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	rows := make([]map[string]any, 0, 100)
	for i := offset; i < min(offset+100, total); i++ {
		index := i
		if mode == 2 && i == 100 {
			index = 0
		}
		rows = append(rows, f.backupRow(index))
	}
	var reply map[string]any
	switch f.vendor {
	case provider.TencentCVM:
		reply = map[string]any{"Response": map[string]any{"TotalCount": total, "BackupSet": rows}}
	case provider.AlibabaECS:
		reply = map[string]any{"PageNumber": offset/100 + 1, "PageSize": 100}
		if f.cluster {
			reply["ClusterBackups"] = rows
		} else {
			reply["TotalCount"], reply["Backups"] = total, map[string]any{"Backup": rows}
		}
	case provider.HuaweiECS:
		reply = map[string]any{"total_num": total, "backup_record_response": rows}
	}
	if err := json.NewEncoder(w).Encode(reply); err != nil {
		t.Error(err)
	}
}

func (f *cacheBackupFixture) pageRequest(r *http.Request, action string) (int, bool) {
	q := r.URL.Query()
	switch f.vendor {
	case provider.TencentCVM:
		var input struct {
			InstanceId, BeginTime, EndTime string
			Offset, Limit                  int
			Status                         []int
		}
		body, err := io.ReadAll(r.Body)
		valid := err == nil && json.Unmarshal(body, &input) == nil && r.Method == http.MethodPost &&
			r.Host == "redis.tencentcloudapi.com" && r.Header.Get("X-TC-Region") == f.region && r.Header.Get("X-TC-Version") == "2018-04-12" &&
			action == "DescribeInstanceBackups" && r.Header.Get("X-TC-Token") == fixtureLaunchSession &&
			validFixtureTencentSignature(r, body, fixtureLaunchKey, fixtureLaunchSecret) &&
			input.InstanceId == f.id && input.Limit == 100 && len(input.Status) == 2 &&
			validCacheBackupWindow(time.DateTime, input.BeginTime, input.EndTime)
		return input.Offset, valid
	case provider.AlibabaECS:
		page, err := strconv.Atoi(q.Get("PageNumber"))
		wantAction, skipShards := "DescribeBackups", ""
		if f.cluster {
			wantAction, skipShards = "DescribeClusterBackupList", "True"
		}
		valid := err == nil && r.Method == http.MethodPost && r.Host == "r-kvstore."+f.region+".aliyuncs.com" &&
			action == wantAction && r.Header.Get("X-ACS-Version") == "2015-01-01" && r.Header.Get("X-ACS-Security-Token") == fixtureLaunchSession &&
			validFixtureAlibabaSignature(r, fixtureLaunchKey, fixtureLaunchSecret) && q.Get("InstanceId") == f.id &&
			q.Get("PageSize") == "100" && q.Get("RegionId") == f.region && q.Get("NoShardBackup") == skipShards &&
			validCacheBackupWindow("2006-01-02T15:04Z", q.Get("StartTime"), q.Get("EndTime"))
		return (page - 1) * 100, valid
	default:
		offset, err := strconv.Atoi(q.Get("offset"))
		valid := err == nil && r.Method == http.MethodGet && r.Host == "dcs."+f.region+".myhuaweicloud.com" &&
			r.URL.Path == "/v2/"+fixtureHuaweiProject+"/instances/"+f.id+"/backups" &&
			r.Header.Get("X-Auth-Token") == fixtureHuaweiIAM && q.Get("limit") == "100" &&
			validCacheBackupWindow("20060102150405", q.Get("begin_time"), q.Get("end_time"))
		return offset, valid
	}
}

func validCacheBackupWindow(layout, start, end string) bool {
	from, before := time.Parse(layout, start)
	until, after := time.Parse(layout, end)
	return before == nil && after == nil && until.Sub(from) == provider.CacheBackupWindow
}

func (f *cacheBackupFixture) backupRow(i int) map[string]any {
	at := f.at.Add(-time.Duration(i) * time.Minute)
	stop := at.Add(time.Second)
	switch f.vendor {
	case provider.TencentCVM:
		zone := time.FixedZone("UTC+08", 8*60*60)
		return map[string]any{"BackupId": fmt.Sprintf("backup-%d", i), "InstanceId": f.id, "Region": f.region,
			"StartTime": at.In(zone).Format(time.DateTime), "EndTime": stop.In(zone).Format(time.DateTime),
			"ExpireTime": at.AddDate(0, 0, 7).In(zone).Format(time.DateTime), "Status": 2, "Locked": 0, "BackupType": "1",
			"BackupSize": 411, "Remark": "fixture-restricted-cache-backup"}
	case provider.AlibabaECS:
		if f.cluster {
			return map[string]any{"ClusterBackupId": fmt.Sprintf("cb-%d", i), "ClusterBackupMode": "Automated", "IsAvail": 1,
				"ClusterBackupStatus": "OK", "ClusterBackupStartTime": at.Format(time.RFC3339), "ClusterBackupEndTime": stop.Format(time.RFC3339),
				"Backups": []map[string]any{{"BackupDownloadURL": "https://fixture-restricted-cache-backup.example.test"}}}
		}
		return map[string]any{"BackupId": i + 1, "BackupMode": "Manual", "NodeInstanceId": f.id, "BackupStatus": "Success", "BackupSize": 4096,
			"BackupStartTime": at.Format(time.RFC3339), "BackupEndTime": stop.Format(time.RFC3339),
			"BackupDownloadURL": "https://fixture-restricted-cache-backup.example.test"}
	default:
		return map[string]any{"backup_id": fmt.Sprintf("backup-%d", i), "instance_id": f.id, "backup_type": "auto",
			"status": "succeed", "size": 4096, "created_at": at.Format(time.RFC3339), "is_support_restore": "TRUE",
			"backup_name": "fixture-restricted-cache-backup"}
	}
}
