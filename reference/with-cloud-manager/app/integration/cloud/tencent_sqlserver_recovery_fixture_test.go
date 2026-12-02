package cloudtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/provider"
)

const (
	sqlRecoverySource       = "mssql-recoverysource"
	sqlRecoveryTarget       = "mssql-recoverytarget"
	sqlRecoveryVPC          = "vpc-isolatedrds"
	sqlRecoverySubnet       = "subnet-isolatedrds"
	sqlRecoveryGroup        = "sg-isolatedrds"
	sqlRecoveryZone         = "ap-guangzhou-3"
	sqlRecoveryFlow         = 128374
	sqlRecoveryDB           = "fixture_private_database"
	sqlRecoveryOtherDB      = "fixture_second_database"
	sqlRecoveryUnselectedDB = "fixture_unselected_database"
	sqlRecoveryGroupID      = "2"
	sqlRecoveryFileID       = "9007199254740995"
)

const (
	sqlRecoveryNormal int32 = iota
	sqlRecoveryOpenGroup
	sqlRecoveryOccupiedTarget
	sqlRecoveryPartialBackup
	sqlRecoveryWrongFlow
	sqlRecoveryWrongDatabase
	sqlRecoveryLostReceipt
	sqlRecoveryWindowDrift
	sqlRecoveryIncompleteDatabaseSet
	sqlRecoveryWrongRestoreTime
	sqlRecoverySelectionDrift
	sqlRecoveryForeignFile
	sqlRecoveryFileWrongName
	sqlRecoveryFileDuplicate
	sqlRecoveryReplicaDrift
	sqlRecoveryCrossPolicyMissing
	sqlRecoveryWrongTargetRegion
	sqlRecoveryCrossBackupDisabled
	sqlRecoveryCrossBackupWrongRegion
	sqlRecoveryReplicaFileMissing
	sqlRecoveryReplicaFileInvalidAddress
	sqlRecoveryReplicaFileDuplicate
)

type tencentSQLRecoveryFixture struct {
	databaseBackupsFixture
	mode, writes      atomic.Int32
	operation         atomic.Pointer[string]
	created           atomic.Pointer[[]string]
	point             time.Time
	selected          bool
	file              bool
	destinationRegion string
}

type sqlRecoveryNativeRequest struct {
	InstanceId, TargetInstanceId, TargetRegion, StartTime, EndTime, BackupFormat, Time string
	GroupId, DatabaseName                                                              string
	BackupId, FlowId                                                                   int64
	Offset, Limit, Group, Type, Strategy, TargetType, RestoreType                      int
	InstanceIdSet, SubnetIds, DBs                                                      []string
	RenameRestore                                                                      []struct{ OldName, NewName string }
}

func (f *tencentSQLRecoveryFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	action := r.Header.Get("X-TC-Action")
	if action == "GetCallerIdentity" {
		f.serveDatabase(t, w, r)
		return
	}
	body, err := io.ReadAll(r.Body)
	var input sqlRecoveryNativeRequest
	decodeErr := json.Unmarshal(body, &input)
	host, version := "sqlserver.tencentcloudapi.com", "2018-03-28"
	if action == "DescribeSubnets" {
		host, version = "vpc.tencentcloudapi.com", "2017-03-12"
	}
	if err != nil || decodeErr != nil || r.Method != http.MethodPost || r.Host != host ||
		r.Header.Get("X-TC-Version") != version || r.Header.Get("X-TC-Region") != f.requestRegion(action, input) ||
		r.Header.Get("X-TC-Token") != fixtureLaunchSession || !validFixtureTencentSignature(r, body, fixtureLaunchKey, fixtureLaunchSecret) {
		t.Error("invalid SQL Server recovery protocol or signature")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	response, valid := f.answer(action, input)
	if !valid {
		t.Errorf("unexpected SQL Server recovery request for %s", action)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if (action == "RestoreInstance" || action == "RollbackInstance") && f.mode.Load() == sqlRecoveryLostReceipt {
		connection, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			err = connection.Close()
		}
		if err != nil {
			t.Error(err)
		}
		return
	}
	testsupport.WriteJSON(t, w, map[string]any{"Response": response})
}

func (f *tencentSQLRecoveryFixture) targetRegion() string {
	if f.destinationRegion != "" {
		return f.destinationRegion
	}
	return f.region
}

func (f *tencentSQLRecoveryFixture) requestRegion(action string, input sqlRecoveryNativeRequest) string {
	switch action {
	case "DescribeSubnets", "DescribeDBSecurityGroups":
		return f.targetRegion()
	case "DescribeDBInstancesAttribute":
		if input.InstanceId == sqlRecoveryTarget {
			return f.targetRegion()
		}
	case "DescribeDBInstances", "DescribeDatabases":
		if slices.Equal(input.InstanceIdSet, []string{sqlRecoveryTarget}) {
			return f.targetRegion()
		}
	}
	return f.region
}

func (f *tencentSQLRecoveryFixture) answer(action string, input sqlRecoveryNativeRequest) (map[string]any, bool) {
	mode := f.mode.Load()
	exactBackup := strconv.FormatInt(input.BackupId, 10) == sqlServerPackagedBackupID && input.GroupId == ""
	if f.file {
		exactBackup = strconv.FormatInt(input.BackupId, 10) == sqlRecoveryFileID && input.GroupId == sqlRecoveryGroupID
	}
	restoreType := 1
	exactPoint := false
	if !f.point.IsZero() {
		restoreType = 0
		exactPoint = input.BackupId == 0 && input.Time == fixtureSQLRecoveryPointStamp(f.point)
	}
	switch action {
	case "DescribeDBInstances":
		if len(input.InstanceIdSet) != 1 || (input.Limit != 2 && input.Limit != 50) || input.Offset != 0 {
			return nil, false
		}
		id := input.InstanceIdSet[0]
		row := f.databaseRow(provider.TencentSQLServer, id, "source-db", "2019", f.region)
		row["Storage"], row["Model"], row["InstanceType"], row["Vip"] = 40, 1, "cvmHA", "10.1.2.3"
		row["Type"], row["VersionName"] = "CLOUD_SSD", "SQL Server 2019 Enterprise"
		if id == f.id && f.destinationRegion != "" && !f.point.IsZero() {
			row["CrossBackupEnabled"] = "enable"
			row["CrossRegions"] = []string{f.destinationRegion}
			if mode == sqlRecoveryCrossBackupDisabled {
				row["CrossBackupEnabled"] = "disable"
			}
			if mode == sqlRecoveryCrossBackupWrongRegion {
				row["CrossRegions"] = []string{"ap-beijing"}
			}
		}
		if id == sqlRecoveryTarget {
			row["UniqVpcId"], row["UniqSubnetId"], row["Zone"], row["Name"] = sqlRecoveryVPC, sqlRecoverySubnet, f.targetRegion()+"-3", "target-db"
			row["Region"] = f.targetRegion()
		}
		return map[string]any{"TotalCount": 1, "DBInstances": []any{row}}, id == f.id || id == sqlRecoveryTarget
	case "DescribeSubnets":
		return map[string]any{"TotalCount": 1, "SubnetSet": []any{map[string]any{
			"VpcId": sqlRecoveryVPC, "SubnetId": sqlRecoverySubnet, "Zone": f.targetRegion() + "-3",
		}}}, len(input.SubnetIds) == 1 && input.SubnetIds[0] == sqlRecoverySubnet
	case "DescribeDBInstancesAttribute":
		return map[string]any{"InstanceId": input.InstanceId, "IsDiskEncryptFlag": 0,
			"TDEConfig": map[string]string{"Encryption": "disable"}}, input.InstanceId == f.id || input.InstanceId == sqlRecoveryTarget
	case "DescribeDBSecurityGroups":
		action := "DROP"
		if mode == sqlRecoveryOpenGroup {
			action = "ACCEPT"
		}
		return map[string]any{"SecurityGroupSet": []any{map[string]any{
			"SecurityGroupId": sqlRecoveryGroup, "InboundSet": []map[string]string{{"Action": action, "Dir": "INPUT"}},
		}}}, input.InstanceId == sqlRecoveryTarget
	case "DescribeBackups":
		if restoreType == 0 {
			return nil, false
		}
		row := f.backupRow(1)
		if f.file {
			row = f.backupRow(2)
			if f.destinationRegion != "" {
				row["CrossBackupStatus"] = []any{
					map[string]any{"CrossRegion": f.destinationRegion, "CrossStatus": 1},
					map[string]any{"CrossRegion": "ap-beijing", "CrossStatus": 4},
				}
			}
		}
		if mode == sqlRecoveryPartialBackup {
			row["Strategy"] = 1
		}
		if mode == sqlRecoveryReplicaDrift {
			row["CrossBackupStatus"] = []any{map[string]any{"CrossRegion": f.targetRegion(), "CrossStatus": 4}}
		}
		inventory := input.BackupId == 0 && input.Limit == 100
		exactLookup := exactBackup && input.Limit == 2 && input.BackupFormat == "pkg" && input.Strategy == 0
		return map[string]any{"TotalCount": 1, "Backups": []any{row}},
			input.InstanceId == f.id && input.Offset == 0 && input.Group == 1 && input.Type == 1 &&
				input.StartTime < input.EndTime && (inventory || exactLookup)
	case "DescribeDBRestoreTime":
		if f.file {
			return nil, false
		}
		names := []any{map[string]string{"OldName": sqlRecoveryDB}}
		if f.selected {
			names = append(names, map[string]string{"OldName": sqlRecoveryUnselectedDB})
			if mode != sqlRecoverySelectionDrift {
				names = append(names, map[string]string{"OldName": sqlRecoveryOtherDB})
			}
		}
		return map[string]any{"TotalCount": len(names), "Details": names},
			input.InstanceId == f.id && input.TargetInstanceId == sqlRecoveryTarget && (exactBackup && restoreType == 1 || exactPoint)
	case "DescribeBackupFiles":
		if !f.file || input.InstanceId != f.id || input.GroupId != sqlRecoveryGroupID ||
			input.DatabaseName != sqlRecoveryDB || input.Offset != 0 || input.Limit != 2 {
			return nil, false
		}
		id, name, region := sqlRecoveryFileID, sqlRecoveryDB, f.region
		if mode == sqlRecoveryForeignFile {
			id = "9007199254740996"
			region = "ap-shanghai"
		}
		if mode == sqlRecoveryFileWrongName {
			name = "unrelated_database"
		}
		backupFile := map[string]any{
			"Id": json.Number(id), "DBs": []string{name}, "Region": region,
			"DownloadLink": backupFixtureURL, "FileName": "fixture_private_path.bak",
		}
		if f.destinationRegion != "" {
			copyRegion, address := f.destinationRegion, backupFixtureURL
			if mode == sqlRecoveryReplicaFileMissing {
				copyRegion = "ap-nanjing"
			}
			if mode == sqlRecoveryReplicaFileInvalidAddress {
				address = "pending"
			}
			replica := map[string]string{"CrossRegion": copyRegion, "CrossInternalAddr": address}
			replicas := []any{replica}
			if mode == sqlRecoveryReplicaFileDuplicate {
				replicas = append(replicas, replica)
			}
			backupFile["CrossBackupAddr"] = replicas
		}
		files := []any{backupFile}
		if mode == sqlRecoveryFileDuplicate {
			files = append(files, files[0])
		}
		return map[string]any{"TotalCount": len(files), "BackupFiles": files}, true
	case "DescribeRestoreTimeRange":
		start := f.point.Add(-time.Minute)
		destination := ""
		if f.operation.Load() != nil {
			destination = sqlRecoveryTarget
		}
		if mode == sqlRecoveryWindowDrift && input.TargetInstanceId == sqlRecoveryTarget {
			start = f.point.Add(time.Second)
		}
		return map[string]any{"MinTime": fixtureSQLRecoveryPointStamp(start), "MaxTime": fixtureSQLRecoveryPointStamp(f.point.Add(time.Minute))},
			restoreType == 0 && input.InstanceId == f.id && input.TargetInstanceId == destination
	case "DescribeDatabases":
		if len(input.InstanceIdSet) != 1 || input.Offset != 0 || input.Limit != 100 {
			return nil, false
		}
		id := input.InstanceIdSet[0]
		if id == f.id && restoreType == 0 {
			names := []any{fixtureSQLRecoveryDatabase(sqlRecoveryDB)}
			if mode == sqlRecoveryIncompleteDatabaseSet {
				names = append(names, fixtureSQLRecoveryDatabase("extra_source_database"))
			}
			return map[string]any{"TotalCount": len(names), "DBInstances": []any{map[string]any{
				"InstanceId": f.id, "DBDetails": names,
			}}}, true
		}
		names := []any{}
		got := f.created.Load()
		if got != nil && mode != sqlRecoveryWrongDatabase {
			for _, name := range *got {
				names = append(names, fixtureSQLRecoveryDatabase(name))
			}
		} else if got != nil || mode == sqlRecoveryOccupiedTarget {
			names = append(names, fixtureSQLRecoveryDatabase("unrelated"))
		}
		return map[string]any{"TotalCount": len(names), "DBInstances": []any{map[string]any{
			"InstanceId": sqlRecoveryTarget, "DBDetails": names,
		}}}, id == sqlRecoveryTarget
	case "RestoreInstance", "RollbackInstance":
		token := f.operation.Load()
		expected := []string{sqlRecoveryDB}
		if f.selected && !f.file {
			expected = append(expected, sqlRecoveryOtherDB)
		}
		if token == nil || input.InstanceId != f.id || input.TargetInstanceId != sqlRecoveryTarget ||
			input.Type != 1 || len(input.RenameRestore) != len(expected) {
			return nil, false
		}
		source, hashBytes := "", 16
		if restoreType == 0 {
			if !exactPoint || action != "RollbackInstance" || !slices.Equal(input.DBs, expected) {
				return nil, false
			}
			source, hashBytes = f.point.Format(time.RFC3339), 12
			if f.selected {
				source = "time:" + source
			}
		} else if !exactBackup || input.Time != "" || action != "RestoreInstance" || len(input.DBs) != 0 {
			return nil, false
		} else if f.file {
			source, hashBytes = "file:group-"+sqlRecoveryGroupID+":"+sqlRecoveryFileID, 12
		} else if f.selected {
			source, hashBytes = "backup:"+sqlServerPackagedBackupID, 12
		}
		if f.destinationRegion != "" {
			if restoreType == 0 {
				source = "time:" + f.point.Format(time.RFC3339)
			} else if !f.file {
				source = "backup:" + sqlServerPackagedBackupID
			}
			source, hashBytes = source+":target:"+f.destinationRegion, 12
		}
		prefix := "cmp_" + *token + "_"
		if source != "" {
			digest := sha256.Sum256([]byte(source + "\x00" + strings.Join(expected, "\x00")))
			prefix += hex.EncodeToString(digest[:16]) + "_"
		}
		created := make([]string, len(expected))
		for i, oldName := range expected {
			hash := sha256.Sum256([]byte(oldName))
			name := prefix + hex.EncodeToString(hash[:hashBytes])
			if input.RenameRestore[i].OldName != oldName || input.RenameRestore[i].NewName != name {
				return nil, false
			}
			created[i] = name
		}
		f.writes.Add(1)
		f.created.Store(&created)
		return map[string]any{"FlowId": sqlRecoveryFlow}, true
	case "DescribeRestoreTask":
		id := sqlRecoveryTarget
		if mode == sqlRecoveryWrongFlow {
			id = "mssql-unrelated"
		}
		stamp := fixtureSQLRecoveryPointStamp(f.point)
		if mode == sqlRecoveryWrongRestoreTime {
			stamp = fixtureSQLRecoveryPointStamp(f.point.Add(time.Second))
		}
		targetRegion := f.targetRegion()
		if mode == sqlRecoveryWrongTargetRegion {
			targetRegion = f.region
		}
		return map[string]any{"TotalCount": 1, "Tasks": []any{map[string]any{
				"TargetInstanceId": id, "TargetRegion": targetRegion, "TargetType": 1, "RestoreType": restoreType, "RestoreTime": stamp,
				"FlowId": sqlRecoveryFlow, "RestoreId": 1, "Status": 2,
			}}}, input.InstanceId == f.id && input.TargetRegion == f.targetRegion() && input.StartTime < input.EndTime &&
				input.TargetType == 1 && input.RestoreType == restoreType && input.FlowId == sqlRecoveryFlow && input.Limit == 2 && input.Offset == 0
	default:
		return nil, false
	}
}

func fixtureSQLRecoveryPointStamp(at time.Time) string {
	return at.In(time.FixedZone("UTC+08", 8*60*60)).Format(time.DateTime)
}

func fixtureSQLRecoveryDatabase(name string) map[string]any {
	return map[string]any{"Name": name, "Status": 2, "InternalStatus": "ONLINE", "Encryption": "disable"}
}
