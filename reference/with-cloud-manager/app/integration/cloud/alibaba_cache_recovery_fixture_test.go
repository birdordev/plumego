package cloudtest

import (
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

const fixtureAlibabaClonePassword = "FixtureClone-7+safe"
const fixtureAlibabaCloneCluster = "cb-fixture"

type alibabaCacheCloneFixture struct {
	cacheFixture
	placement provider.CacheRecoveryPlacement
	cluster   bool
	classic   *alibabaClassicRestoreFixture
	last      atomic.Pointer[cacheCloneResult]
	writes    atomic.Int32
	badBackup atomic.Bool
	badTarget atomic.Bool
	dropReply atomic.Bool
	pending   atomic.Bool
}

func (f *alibabaCacheCloneFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Host == "sts.aliyuncs.com" && f.alibaba(t, w, r) {
		return
	}
	action, host, version := r.Header.Get("X-ACS-Action"), "r-kvstore."+f.region+".aliyuncs.com", "2015-01-01"
	if action == "DescribeVSwitches" {
		host, version = "vpc."+f.region+".aliyuncs.com", "2016-04-28"
	}
	if r.Host != host || r.Header.Get("X-ACS-Version") != version || r.Header.Get("X-ACS-Security-Token") != fixtureLaunchSession ||
		!validFixtureAlibabaSignature(r, fixtureLaunchKey, fixtureLaunchSecret) {
		t.Errorf("invalid signature or endpoint for %s", action)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	query := r.URL.Query()
	last := f.last.Load()
	var result any
	switch action {
	case "DescribeInstances":
		if query.Get("PageSize") != "50" || query.Get("PageNumber") != "1" || query.Get("RegionId") != f.region {
			break
		}
		rows := []map[string]any{}
		if query.Get("InstanceIds") == f.id {
			rows = append(rows, f.cloneRow())
		} else if last != nil && query.Get("InstanceIds") == "" && query.Get("Tag.1.Key") == "plumego-cmp-cache-restore" && query.Get("Tag.1.Value") == last.marker {
			row := f.cloneRow()
			row["InstanceId"], row["InstanceName"] = last.id, last.name
			row["VpcId"], row["VSwitchId"], row["ZoneId"] = f.placement.VPC, f.placement.Subnet, f.placement.Zone
			row["Tags"] = map[string]any{"Tag": []map[string]string{{"Key": query.Get("Tag.1.Key"), "Value": last.marker}}}
			if f.pending.Swap(false) {
				row["InstanceStatus"] = "BackupRecovering"
			}
			rows = append(rows, row)
		}
		f.writePage(t, w, 0, len(rows), rows)
		return
	case "CreateBackup":
		if f.classic != nil {
			result, _ = f.classic.backup.create(query)
		}
	case "DescribeLogicInstanceTopology":
		if f.classic != nil {
			result = f.classic.topology(f.id, last, query.Get("InstanceId"), f.badTarget.Load())
		}
	case "DescribeBackups", "DescribeClusterBackupList":
		if query.Get("InstanceId") != f.id || query.Get("RegionId") != f.region || query.Get("StartTime") >= query.Get("EndTime") ||
			query.Get("PageSize") != "100" || query.Get("PageNumber") != "1" {
			break
		}
		if action == "DescribeBackups" && f.classic != nil {
			result = f.classic.files(query)
		} else if action == "DescribeBackups" && !f.cluster {
			result = f.file()
		} else if f.cluster && query.Get("ClusterBackupId") == fixtureAlibabaCloneCluster && query.Get("NoShardBackup") == "False" {
			result = f.clusterSet()
		}
	case "DescribeVSwitches":
		if query.Get("VpcId") == f.placement.VPC && query.Get("VSwitchId") == f.placement.Subnet && query.Get("VSwitchOwnerId") == f.account &&
			query.Get("RegionId") == f.region && query.Get("PageNumber") == "1" && query.Get("PageSize") == "10" {
			account, _ := strconv.ParseInt(f.account, 10, 64)
			result = map[string]any{"PageNumber": 1, "PageSize": 10, "TotalCount": 1, "VSwitches": map[string]any{
				"VSwitch": []map[string]any{{"VpcId": f.placement.VPC, "VSwitchId": f.placement.Subnet, "ZoneId": f.placement.Zone,
					"RegionId": f.region, "Status": "Available", "OwnerId": account}},
			}}
		}
	case "CreateInstance", "CreateTairInstance":
		result = f.create(t, r, action)
	default:
		if last != nil {
			result = f.readIsolation(action, query, last.id)
		}
	}
	if result == nil {
		t.Errorf("invalid Alibaba cache recovery request %s", action)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeCacheBackupFixtureJSON(t, w, result)
}

func (f *alibabaCacheCloneFixture) cloneRow() map[string]any {
	row := f.row(0, false)
	row["ArchitectureType"], row["ComputingType"] = "standard", "Ecs"
	row["ChargeType"], row["NetworkType"], row["NodeType"] = "PostPaid", "VPC", "MASTER_SLAVE"
	if f.classic != nil {
		row["ArchitectureType"], row["ComputingType"], row["NodeType"] = "cluster", "Machine", "double"
		row["InstanceType"], row["InstanceClass"], row["EngineVersion"], row["Capacity"] = "Redis", fixtureAlibabaClassicClass, "5.0", 2048
	} else if f.cluster {
		row["ArchitectureType"], row["InstanceClass"], row["ShardCount"] = "cluster", "tair.rdb.with.proxy.1g", 2
	} else {
		row["InstanceType"], row["InstanceClass"] = "Redis", "redis.amber.master.small.default"
	}
	return row
}

func (f *alibabaCacheCloneFixture) file() any {
	start := time.Now().UTC().Add(-time.Hour)
	expiry := start.Add(2 * time.Hour)
	if f.badBackup.Load() {
		expiry = start.Add(30 * time.Minute)
	}
	return map[string]any{"PageNumber": 1, "PageSize": 100, "TotalCount": 1, "Backups": map[string]any{"Backup": []map[string]any{{
		"BackupId": alibabaBackupFileA, "NodeInstanceId": f.id, "BackupStatus": "Success", "BackupType": "FullBackup",
		"BackupMode": "Manual", "BackupDBNames": "all", "BackupSize": 1024, "BackupDownloadURL": alibabaBackupDownloadURL,
		"BackupStartTime": start.Format(time.RFC3339), "BackupEndTime": start.Add(time.Minute).Format(time.RFC3339),
		"ExpectExpireTime": expiry.Format(time.RFC3339),
	}}}}
}

func (f *alibabaCacheCloneFixture) clusterSet() any {
	start := time.Now().UTC().Add(-time.Hour)
	files := []map[string]string{
		{"BackupId": strconv.FormatUint(alibabaBackupFileA, 10), "InstanceName": f.id + "-db-0", "IsAvail": "1", "BackupStatus": "OK"},
		{"BackupId": strconv.FormatUint(alibabaBackupFileB, 10), "InstanceName": f.id + "-db-1", "IsAvail": "1", "BackupStatus": "OK"},
	}
	if f.badBackup.Load() {
		files = files[:1]
	}
	return map[string]any{"PageNumber": 1, "PageSize": 100, "ClusterBackups": []map[string]any{{
		"ClusterBackupId": fixtureAlibabaCloneCluster, "ClusterBackupStatus": "OK", "IsAvail": 1,
		"ClusterBackupStartTime": start.Format(time.RFC3339), "ClusterBackupEndTime": start.Add(time.Minute).Format(time.RFC3339),
		"ExpectExpireTime": start.Add(2 * time.Hour).Format(time.RFC3339), "ClusterBackupSize": "2048", "Backups": files,
	}}}
}

func (f *alibabaCacheCloneFixture) create(t *testing.T, r *http.Request, action string) any {
	t.Helper()
	if err := r.ParseForm(); err != nil || r.URL.RawQuery != "" {
		t.Error("invalid clone form")
		return nil
	}
	fields := r.PostForm
	marker := fields.Get("Tag.1.Value")
	expected := url.Values{
		"RegionId": {f.region}, "ZoneId": {f.placement.Zone}, "VpcId": {f.placement.VPC}, "VSwitchId": {f.placement.Subnet},
		"InstanceName": {fields.Get("InstanceName")}, "ChargeType": {"PostPaid"}, "EngineVersion": {"6.0"},
		"Password": {fixtureAlibabaClonePassword}, "SrcDBInstanceId": {f.id}, "Tag.1.Key": {"plumego-cmp-cache-restore"}, "Tag.1.Value": {marker},
	}
	if f.classic != nil {
		expected.Set("EngineVersion", "5.0")
		expected.Set("InstanceType", "Redis")
		expected.Set("InstanceClass", fixtureAlibabaClassicClass)
		expected.Set("BackupId", strconv.FormatUint(alibabaBackupFileA, 10)+","+strconv.FormatUint(alibabaBackupFileB, 10))
		expected.Set("NodeType", "double")
		expected.Set("NetworkType", "VPC")
		if action != "CreateInstance" {
			return nil
		}
	} else if f.cluster {
		expected.Set("InstanceType", "tair_rdb")
		expected.Set("InstanceClass", "tair.rdb.with.proxy.1g")
		expected.Set("ClusterBackupId", fixtureAlibabaCloneCluster)
		expected.Set("ShardCount", "2")
		expected.Set("ShardType", "MASTER_SLAVE")
		expected.Set("AutoPay", "true")
		expected.Set("ClientToken", fields.Get("ClientToken"))
		if action != "CreateTairInstance" || len(fields.Get("ClientToken")) != 26 {
			return nil
		}
	} else {
		expected.Set("InstanceType", "Redis")
		expected.Set("InstanceClass", "redis.amber.master.small.default")
		expected.Set("BackupId", strconv.FormatUint(alibabaBackupFileA, 10))
		expected.Set("NodeType", "MASTER_SLAVE")
		expected.Set("NetworkType", "VPC")
		if action != "CreateInstance" {
			return nil
		}
	}
	if len(marker) != 64 || fields.Get("InstanceName") == "" || fields.Encode() != expected.Encode() {
		t.Error("clone parameters did not match the approved destination and backup")
		return nil
	}
	last := &cacheCloneResult{id: "r-copy" + strconv.Itoa(int(f.writes.Add(1))), name: fields.Get("InstanceName"), marker: marker}
	f.last.Store(last)
	if f.dropReply.Load() {
		panic(http.ErrAbortHandler)
	}
	return map[string]string{"InstanceId": last.id, "RequestId": alibabaBackupRequestID}
}

func (f *alibabaCacheCloneFixture) readIsolation(action string, query url.Values, id string) any {
	if action == "DescribeGlobalSecurityIPGroupRelation" {
		if f.classic != nil {
			return nil
		}
		if query.Get("RegionId") != f.region || query.Get("DBClusterId") != id {
			return nil
		}
		groups := []map[string]string{}
		if f.badTarget.Load() {
			groups = append(groups, map[string]string{"GlobalSecurityGroupId": "g-fixture", "GIpList": "10.0.0.0/8"})
		}
		return map[string]any{"DBClusterId": id, "GlobalSecurityIPGroupRel": groups}
	}
	if query.Get("InstanceId") != id {
		return nil
	}
	switch action {
	case "DescribeInstanceAttribute":
		return map[string]any{"Instances": map[string]any{"DBInstanceAttribute": []map[string]string{{
			"InstanceId": id, "RegionId": f.region, "VpcAuthMode": "Open",
		}}}}
	case "DescribeDBInstanceNetInfo":
		return map[string]any{"InstanceNetworkType": "VPC", "NetInfoItems": map[string]any{"InstanceNetInfo": []map[string]string{{
			"IPType": "Private", "DBInstanceNetType": "2", "VPCId": f.placement.VPC, "VSwitchId": f.placement.Subnet, "IPAddress": "10.22.7.8",
		}}}}
	case "DescribeSecurityIps":
		return map[string]any{"SecurityIpGroups": map[string]any{"SecurityIpGroup": []map[string]string{{
			"SecurityIpGroupName": "default", "SecurityIpList": "127.0.0.1",
		}}}}
	case "DescribeSecurityGroupConfiguration":
		return map[string]any{"Items": map[string]any{"EcsSecurityGroupRelation": []map[string]string{}}}
	default:
		return nil
	}
}
