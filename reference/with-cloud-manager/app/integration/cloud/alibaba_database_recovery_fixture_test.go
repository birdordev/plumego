package cloudtest

import (
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/provider"
)

const (
	alibabaRecoverySource            = "rm-recoverysource"
	alibabaRecoveryTarget            = "rm-recoverytarget"
	alibabaRecoveryVPC               = "vpc-isolatedrds"
	alibabaRecoverySubnet            = "vsw-isolatedrds"
	alibabaRecoveryJob               = "1E43AAE0-BEE8-43DA-860D-EAF2AA0724DC"
	alibabaRecoveryKey               = "749c1df7-1c08-4239-85f6-7db1213557ae"
	alibabaRecoveryPublicSource      = 1
	alibabaRecoveryPublicTarget      = 2
	alibabaRecoveryWrongKey          = 3
	alibabaRecoveryLostReceipt       = 4
	alibabaRecoveryOpenList          = 5
	alibabaRecoverySecurityLink      = 6
	alibabaRecoveryWrongSwitch       = 7
	alibabaRecoverySourceTDE         = 8
	alibabaRecoveryWrongStandby      = 9
	alibabaRecoveryUnavailableBackup = 10
	alibabaRecoveryColdDatabase      = 11
	alibabaRecoveryPartialPhysical   = 12
	alibabaRecoveryWrongTimeZone     = 13
	alibabaRecoveryWrongCollation    = 14
	alibabaRecoveryInconsistentPages = 15
)

type alibabaDatabaseRecoveryFixture struct {
	databaseFixture
	point                                       time.Time
	backupID, engine, version, category, target string
	backupMethod                                string
	placement                                   provider.DatabaseRecoveryPlacement
	mode, writes                                atomic.Int32
	token                                       atomic.Value
}

func (f *alibabaDatabaseRecoveryFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	action := r.Header.Get("X-ACS-Action")
	switch action {
	case "DescribeVSwitches":
		f.recoverySwitch(t, w, r)
		return
	case "GetCallerIdentity", "DescribeDBInstances":
		f.serveDatabase(t, w, r)
		return
	}
	if r.Method != http.MethodPost || r.Host != "rds.aliyuncs.com" || r.Header.Get("X-ACS-Version") != "2014-08-15" ||
		r.Header.Get("X-ACS-Security-Token") != fixtureLaunchSession || !validFixtureAlibabaSignature(r, fixtureLaunchKey, fixtureLaunchSecret) {
		t.Error("unexpected recovery request signature or scope")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	id, mode := q.Get("DBInstanceId"), f.mode.Load()
	if id != f.id && id != f.target {
		t.Error("recovery request targeted an unrelated instance")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch action {
	case "CloneDBInstance":
		restoreTime := ""
		if f.backupID == "" {
			restoreTime = f.point.UTC().Format(time.RFC3339)
		}
		switchID, standby, parameters := f.placement.Subnet, "", 15
		backupType := ""
		if f.engine == "SQLServer" {
			backupType, parameters = "FullBackup", parameters+1
		}
		if f.category == "HighAvailability" {
			switchID += "," + f.placement.Subnet
			standby, parameters = f.placement.Zone, parameters+1
		}
		if id != f.id || q.Get("ClientToken") != f.token.Load() ||
			q.Get("RegionId") != f.region || q.Get("RestoreTime") != restoreTime || q.Get("BackupId") != f.backupID || q.Get("BackupType") != backupType ||
			q.Get("DBInstanceDescription") != recoveryName || q.Get("InstanceNetworkType") != "VPC" ||
			q.Get("VPCId") != f.placement.VPC || q.Get("VSwitchId") != switchID || q.Get("ZoneId") != f.placement.Zone || q.Get("ZoneIdSlave1") != standby ||
			q.Get("PayType") != "Postpaid" || q.Get("Category") != f.category || q.Get("DBInstanceClass") != f.placement.Flavor ||
			q.Get("DBInstanceStorageType") != f.placement.StorageType || q.Get("DBInstanceStorage") != strconv.Itoa(f.placement.StorageGiB) || q.Get("DeletionProtection") != "true" || len(q) != parameters {
			t.Error("clone request did not preserve the approved plan")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.writes.Add(1)
		if mode == alibabaRecoveryLostReceipt {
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
	case "DescribeLocalAvailableRecoveryTime":
		if f.engine == "SQLServer" || id != f.id || q.Get("Region") != f.region || len(q) != 2 {
			t.Error("unscoped restore window request")
		}
	case "DescribeDatabases":
		page, err := strconv.Atoi(q.Get("PageNumber"))
		if f.engine != "SQLServer" || id != f.id || q.Get("PageSize") != "100" || len(q) != 3 || err != nil || page < 1 || page > 2 {
			t.Error("unexpected SQL Server database enumeration")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		testsupport.WriteJSON(t, w, f.sqlServerDatabases(page, mode))
		return
	case "DescribeBackups":
		if f.backupID == "" || id != f.id || q.Get("StartTime") == "" || q.Get("EndTime") == "" ||
			(q.Get("BackupId") != "" && q.Get("BackupId") != f.backupID) {
			t.Error("backup lookup escaped its source or time range")
		}
	default:
		if len(q) != 1 {
			t.Error("unexpected RDS recovery observation parameters")
		}
	}
	testsupport.WriteJSON(t, w, f.response(t, action, id, mode))
}

func (f *alibabaDatabaseRecoveryFixture) response(t *testing.T, action, id string, mode int32) map[string]any {
	t.Helper()
	target := id == f.target
	switch action {
	case "DescribeBackups":
		row := map[string]any{"BackupId": f.backupID, "DBInstanceId": id, "Engine": f.engine, "BackupType": "FullBackup",
			"BackupMethod": f.backupMethod, "BackupStatus": "Success", "BackupMode": "Manual", "IsAvail": 1,
			"BackupStartTime": f.point.Add(-time.Minute).Format(time.RFC3339), "BackupEndTime": f.point.Format(time.RFC3339)}
		if mode == alibabaRecoveryUnavailableBackup {
			row["IsAvail"] = 0
		}
		if f.backupMethod == "Physical" {
			row["BackupScale"] = "DBInstance"
			if mode == alibabaRecoveryPartialPhysical {
				row["BackupScale"] = "Database"
			}
		}
		return map[string]any{"Items": map[string]any{"Backup": []any{row}}, "PageNumber": 1, "PageRecordCount": 1, "TotalRecordCount": 1}
	case "CloneDBInstance":
		return map[string]any{"DBInstanceId": f.target, "RequestId": alibabaRecoveryJob, "OrderId": "1007893709999"}
	case "DescribeLocalAvailableRecoveryTime":
		return map[string]any{"DBInstanceId": id, "RecoveryBeginTime": f.point.Add(-time.Minute).Format(time.RFC3339),
			"RecoveryEndTime": f.point.Add(time.Minute).Format(time.RFC3339)}
	case "DescribeDBInstanceAttribute":
		return map[string]any{"Items": map[string]any{"DBInstanceAttribute": []any{f.attributes(id, mode)}}}
	case "DescribeDBInstanceNetInfo":
		ipType := "Private"
		if (target && mode == alibabaRecoveryPublicTarget) || (!target && mode == alibabaRecoveryPublicSource) {
			ipType = "Public"
		}
		return map[string]any{"DBInstanceNetInfos": map[string]any{"DBInstanceNetInfo": []any{map[string]string{
			"DBInstanceId": id, "IPType": ipType, "ConnectionString": fixtureDatabaseHost,
		}}}}
	case "DescribeSecurityGroupConfiguration":
		groups := []map[string]string{}
		if !target && mode == alibabaRecoverySecurityLink {
			groups = append(groups, map[string]string{"SecurityGroupId": "sg-outside"})
		}
		return map[string]any{"Items": map[string]any{"EcsSecurityGroupRelation": groups}}
	case "DescribeDBInstanceIPArrayList":
		list := "172.16.8.0/24,127.0.0.1"
		if target && f.engine == "PostgreSQL" {
			list = "127.0.0.1"
		} else if target {
			list = "127.0.0.1/32, 172.16.8.0/24"
		} else if mode == alibabaRecoveryOpenList {
			list = "10.0.0.0/7"
		}
		return map[string]any{"Items": map[string]any{"DBInstanceIPArray": []any{map[string]string{"SecurityIPList": list}}}}
	case "DescribeDBInstanceTDE":
		status := "Disabled"
		if !target && mode == alibabaRecoverySourceTDE {
			status = "Enabled"
		}
		return map[string]any{"TDEStatus": status}
	case "DescribeDBInstanceEncryptionKey":
		key := alibabaRecoveryKey
		if target && mode == alibabaRecoveryWrongKey {
			key = "163a3c6d-7d2a-4ec8-8abd-0273aef16585"
		}
		return map[string]any{"EncryptionKey": key, "EncryptionKeyStatus": "Enabled", "EncryptionKeyList": []any{map[string]string{
			"EncryptionKey": key, "EncryptionKeyStatus": "Enabled", "KeyType": "ServiceKey", "UsedBy": "DiskEncryption",
		}}}
	default:
		t.Errorf("unexpected RDS action %q", action)
		return nil
	}
}

func (f *alibabaDatabaseRecoveryFixture) attributes(id string, mode int32) map[string]any {
	row := f.databaseRow(provider.AlibabaRDS, id, "source-db", f.version, f.region)
	row["Engine"], row["LockMode"] = f.engine, "Unlock"
	row["Category"], row["DBInstanceType"], row["InstanceNetworkType"] = f.category, "Primary", "VPC"
	row["DBInstanceClass"], row["DBInstanceStorageType"], row["DBInstanceStorage"] = f.placement.Flavor, f.placement.StorageType, 30
	if f.engine == "SQLServer" {
		row["TimeZone"], row["Collation"] = "China Standard Time", "Chinese_PRC_CI_AS"
	}
	if id == f.target {
		if mode == alibabaRecoveryWrongTimeZone {
			row["TimeZone"] = "UTC"
		}
		if mode == alibabaRecoveryWrongCollation {
			row["Collation"] = "SQL_Latin1_General_CP1_CI_AS"
		}
		row["VSwitchId"], row["VpcId"], row["ZoneId"] = f.placement.Subnet, f.placement.VPC, f.placement.Zone
		row["DBInstanceDescription"], row["PayType"], row["DeletionProtection"], row["DBInstanceStorage"] = recoveryName, "Postpaid", true, f.placement.StorageGiB
		if f.category == "HighAvailability" {
			zone := f.placement.Zone
			if mode == alibabaRecoveryWrongStandby {
				zone = "cn-hangzhou-c"
			}
			row["SlaveZones"] = map[string]any{"SlaveZone": []any{map[string]string{"ZoneId": zone}}}
		}
	}
	return row
}

func (f *alibabaDatabaseRecoveryFixture) sqlServerDatabases(page int, mode int32) map[string]any {
	const total, pageSize = 101, 100
	offset := (page - 1) * pageSize
	rows := make([]map[string]any, 0, pageSize)
	for index := offset; index < min(offset+pageSize, total); index++ {
		status := "Running"
		if page == 2 && mode == alibabaRecoveryColdDatabase {
			status = "Cold"
		}
		rows = append(rows, map[string]any{
			"DBInstanceId": f.id, "DBName": "database-" + strconv.Itoa(index), "DBStatus": status, "Engine": f.engine,
			"PageNumber": page, "PageSize": pageSize, "TotalCount": total,
		})
	}
	if page == 2 && mode == alibabaRecoveryInconsistentPages {
		rows[0]["TotalCount"] = total + 1
	}
	return map[string]any{"Databases": map[string]any{"Database": rows}}
}

func (f *alibabaDatabaseRecoveryFixture) recoverySwitch(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	q := r.URL.Query()
	if r.Method != http.MethodPost || r.Host != "vpc.aliyuncs.com" || r.Header.Get("X-ACS-Version") != "2016-04-28" ||
		r.Header.Get("X-ACS-Security-Token") != fixtureLaunchSession || !validFixtureAlibabaSignature(r, fixtureLaunchKey, fixtureLaunchSecret) ||
		q.Get("RegionId") != f.region || q.Get("VpcId") != f.placement.VPC || q.Get("VSwitchId") != f.placement.Subnet ||
		q.Get("VSwitchOwnerId") != f.account || q.Get("PageNumber") != "1" || q.Get("PageSize") != "10" {
		t.Error("unexpected database recovery vSwitch query")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	zone := f.placement.Zone
	if f.mode.Load() == alibabaRecoveryWrongSwitch {
		zone = "cn-hangzhou-c"
	}
	testsupport.WriteJSON(t, w, map[string]any{"TotalCount": 1, "PageNumber": 1, "PageSize": 10,
		"VSwitches": map[string]any{"VSwitch": []any{map[string]string{
			"VSwitchId": f.placement.Subnet, "VpcId": f.placement.VPC, "ZoneId": zone,
			"RegionId": f.region, "Status": "Available", "OwnerId": f.account,
		}}}})
}
