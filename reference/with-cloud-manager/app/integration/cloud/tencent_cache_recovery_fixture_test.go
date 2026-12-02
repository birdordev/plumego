package cloudtest

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

const fixtureCacheClonePassword = "FixtureCacheClone1!"
const fixtureCacheCloneReceipt = "fixture-cache-clone-receipt"

type cacheCloneFixture struct {
	cacheFixture
	placement  provider.CacheRecoveryPlacement
	writes     atomic.Int32
	last       atomic.Pointer[cacheCloneResult]
	dropReply  atomic.Bool
	disableSSL atomic.Bool
	pending    atomic.Bool
	expired    atomic.Bool
}

type cacheCloneResult struct{ id, name, marker string }

func (f *cacheCloneFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Host == "sts.tencentcloudapi.com" && f.tencent(t, w, r) {
		return
	}
	body, err := io.ReadAll(r.Body)
	var input map[string]json.RawMessage
	if err != nil || json.Unmarshal(body, &input) != nil || r.Method != http.MethodPost || r.URL.RequestURI() != "/" ||
		r.Header.Get("X-TC-Region") != f.region || r.Header.Get("X-TC-Token") != fixtureLaunchSession ||
		!validFixtureTencentSignature(r, body, fixtureLaunchKey, fixtureLaunchSecret) {
		t.Error("invalid clone protocol")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	last := f.last.Load()
	text := func(key string) string {
		var value string
		if err := json.Unmarshal(input[key], &value); err != nil && input[key] != nil {
			t.Errorf("invalid clone field %s", key)
		}
		return value
	}
	var result any
	action := r.Header.Get("X-TC-Action")
	host, version := "redis.tencentcloudapi.com", "2018-04-12"
	switch action {
	case "DescribeSubnets":
		host, version = "vpc.tencentcloudapi.com", "2017-03-12"
		result = map[string]any{"TotalCount": 1, "SubnetSet": []map[string]string{{"SubnetId": f.placement.Subnet, "VpcId": f.placement.VPC, "Zone": f.placement.Zone}}}
	case "DescribeZones":
		host, version = "cvm.tencentcloudapi.com", "2017-03-12"
		result = map[string]any{"TotalCount": 1, "ZoneSet": []map[string]string{{"Zone": f.placement.Zone, "ZoneId": "100003", "ZoneState": "AVAILABLE"}}}
	case "DescribeInstances":
		rows := []map[string]any{}
		if text("InstanceId") == f.id {
			rows = append(rows, f.row(0, false))
		} else if last != nil && text("InstanceName") == last.name {
			rows = append(rows, f.cloneRow(last))
		}
		result = map[string]any{"TotalCount": len(rows), "InstanceSet": rows}
	case "DescribeInstanceBackups":
		if text("InstanceId") == f.id {
			result = f.backup()
		}
	case "CloneInstances":
		result = f.clone(t, body, text("InstanceName"))
	case "DescribeInstanceSecurityGroup":
		var ids []string
		if last != nil && json.Unmarshal(input["InstanceIds"], &ids) == nil && len(ids) == 1 && ids[0] == last.id {
			result = map[string]any{"InstanceSecurityGroupsDetail": []map[string]any{{"InstanceId": last.id,
				"SecurityGroupDetails": []map[string]string{{"SecurityGroupId": f.placement.SecurityGroup}}}}}
		}
	case "DescribeSSLStatus":
		if last != nil && text("InstanceId") == last.id {
			result = map[string]any{"SSLConfig": !f.disableSSL.Load(), "FeatureSupport": true, "Status": 2, "CertDownloadUrl": "https://private.example/fixture-private-certificate"}
		}
	}
	if result == nil || r.Host != host || r.Header.Get("X-TC-Version") != version {
		t.Errorf("unexpected native call %s", action)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeCacheBackupFixtureJSON(t, w, map[string]any{"Response": result})
}

func (f *cacheCloneFixture) clone(t *testing.T, body []byte, name string) any {
	t.Helper()
	var input struct {
		InstanceId, BackupId, VpcId, SubnetId, Password string
		GoodsNum, ZoneId, BillingMode, Period           int
		NoAuth, EnableSSL                               bool
		SecurityGroupIdList                             []string
		ResourceTags                                    []struct{ TagKey, TagValue string }
	}
	if json.Unmarshal(body, &input) != nil || name == "" || input.InstanceId != f.id || input.BackupId != tencentFixtureBackupID ||
		input.VpcId != f.placement.VPC || input.SubnetId != f.placement.Subnet || input.GoodsNum != 1 || input.ZoneId != 100003 ||
		input.BillingMode != 0 || input.Period != 1 || input.NoAuth || !input.EnableSSL || input.Password != fixtureCacheClonePassword ||
		len(input.SecurityGroupIdList) != 1 || input.SecurityGroupIdList[0] != f.placement.SecurityGroup ||
		len(input.ResourceTags) != 1 || input.ResourceTags[0].TagKey != "plumego-cmp-cache-restore" || len(input.ResourceTags[0].TagValue) != 64 {
		t.Error("clone did not enforce the approved isolated target")
		return nil
	}
	last := &cacheCloneResult{id: "crs-copy" + strconv.Itoa(int(f.writes.Add(1))), name: name, marker: input.ResourceTags[0].TagValue}
	f.last.Store(last)
	if f.dropReply.Load() {
		panic(http.ErrAbortHandler)
	}
	return map[string]any{"InstanceIds": []string{last.id}, "RequestId": fixtureCacheCloneReceipt}
}

func (f *cacheCloneFixture) cloneRow(last *cacheCloneResult) map[string]any {
	if f.pending.Swap(false) {
		return map[string]any{"InstanceId": last.id, "InstanceName": last.name, "RegionId": 1, "Status": 1}
	}
	row := f.row(0, false)
	row["InstanceId"], row["InstanceName"], row["UniqVpcId"] = last.id, last.name, f.placement.VPC
	row["UniqSubnetId"], row["ZoneId"], row["BillingMode"], row["NoAuth"] = f.placement.Subnet, 100003, 0, false
	row["InstanceTags"] = []map[string]string{{"TagKey": "plumego-cmp-cache-restore", "TagValue": last.marker}}
	return row
}

func (f *cacheCloneFixture) backup() any {
	start := time.Now().Add(-time.Hour)
	expiry := start.Add(24 * time.Hour)
	if f.expired.Load() {
		expiry = start.Add(10 * time.Minute)
	}
	return map[string]any{"TotalCount": 1, "BackupSet": []map[string]any{{"InstanceId": f.id, "Region": f.region,
		"BackupId": tencentFixtureBackupID, "BackupType": "0", "Status": 2, "Locked": 0, "FileType": "RDB-Redis 6.2",
		"StartTime": tencentBackupFixtureTime(start), "EndTime": tencentBackupFixtureTime(start.Add(time.Minute)),
		"ExpireTime": tencentBackupFixtureTime(expiry), "Remark": strings.Repeat("x", 20)}}}
}
