package cloudtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/provider"
)

const (
	sqlRecoverySource = "mssql-recoverysource"
	sqlRecoveryTarget = "mssql-recoverytarget"
	sqlRecoveryVPC    = "vpc-isolatedrds"
	sqlRecoverySubnet = "subnet-isolatedrds"
	sqlRecoveryGroup  = "sg-isolatedrds"
	sqlRecoveryZone   = "ap-guangzhou-3"
	sqlRecoveryFlow   = 128374
	sqlRecoveryDB     = "fixture_private_database"
)

const (
	sqlRecoveryNormal int32 = iota
	sqlRecoveryOpenGroup
	sqlRecoveryOccupiedTarget
	sqlRecoveryPartialBackup
	sqlRecoveryWrongFlow
	sqlRecoveryWrongDatabase
	sqlRecoveryLostReceipt
)

type tencentSQLRecoveryFixture struct {
	databaseBackupsFixture
	mode, writes atomic.Int32
	operation    atomic.Pointer[string]
	created      atomic.Pointer[string]
}

type sqlRecoveryNativeRequest struct {
	InstanceId, TargetInstanceId, TargetRegion, StartTime, EndTime, BackupFormat string
	BackupId, FlowId                                                             int64
	Offset, Limit, Group, Type, Strategy, TargetType, RestoreType                int
	InstanceIdSet, SubnetIds                                                     []string
	RenameRestore                                                                []struct{ OldName, NewName string }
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
	host, version := "sqlserver.tencentcloudapi.com", "2018-03-28"
	if action == "DescribeSubnets" {
		host, version = "vpc.tencentcloudapi.com", "2017-03-12"
	}
	if err != nil || json.Unmarshal(body, &input) != nil || r.Method != http.MethodPost || r.Host != host ||
		r.Header.Get("X-TC-Version") != version || r.Header.Get("X-TC-Region") != f.region ||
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
	if action == "RestoreInstance" && f.mode.Load() == sqlRecoveryLostReceipt {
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

func (f *tencentSQLRecoveryFixture) answer(action string, input sqlRecoveryNativeRequest) (map[string]any, bool) {
	mode := f.mode.Load()
	exactBackup := strconv.FormatInt(input.BackupId, 10) == sqlServerPackagedBackupID
	switch action {
	case "DescribeDBInstances":
		if len(input.InstanceIdSet) != 1 || (input.Limit != 2 && input.Limit != 50) || input.Offset != 0 {
			return nil, false
		}
		id := input.InstanceIdSet[0]
		row := f.databaseRow(provider.TencentSQLServer, id, "source-db", "2019", f.region)
		row["Storage"], row["Model"], row["InstanceType"], row["Vip"] = 40, 1, "cvmHA", "10.1.2.3"
		row["Type"], row["VersionName"] = "CLOUD_SSD", "SQL Server 2019 Enterprise"
		if id == sqlRecoveryTarget {
			row["UniqVpcId"], row["UniqSubnetId"], row["Zone"], row["Name"] = sqlRecoveryVPC, sqlRecoverySubnet, sqlRecoveryZone, "target-db"
		}
		return map[string]any{"TotalCount": 1, "DBInstances": []any{row}}, id == f.id || id == sqlRecoveryTarget
	case "DescribeSubnets":
		return map[string]any{"TotalCount": 1, "SubnetSet": []any{map[string]any{
			"VpcId": sqlRecoveryVPC, "SubnetId": sqlRecoverySubnet, "Zone": sqlRecoveryZone,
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
		row := f.backupRow(1)
		if mode == sqlRecoveryPartialBackup {
			row["Strategy"] = 1
		}
		inventory := input.BackupId == 0 && input.Limit == 100
		exactLookup := exactBackup && input.Limit == 2 && input.BackupFormat == "pkg" && input.Strategy == 0
		return map[string]any{"TotalCount": 1, "Backups": []any{row}},
			input.InstanceId == f.id && input.Offset == 0 && input.Group == 1 && input.Type == 1 &&
				input.StartTime < input.EndTime && (inventory || exactLookup)
	case "DescribeDBRestoreTime":
		return map[string]any{"TotalCount": 1, "Details": []any{map[string]string{"OldName": sqlRecoveryDB}}},
			input.InstanceId == f.id && input.TargetInstanceId == sqlRecoveryTarget && exactBackup
	case "DescribeDatabases":
		names := []any{}
		got := f.created.Load()
		if got != nil || mode == sqlRecoveryOccupiedTarget {
			name := "unrelated"
			if got != nil && mode != sqlRecoveryWrongDatabase {
				name = *got
			}
			names = append(names, map[string]any{"Name": name, "Status": 2, "InternalStatus": "ONLINE", "Encryption": "disable"})
		}
		return map[string]any{"TotalCount": len(names), "DBInstances": []any{map[string]any{
			"InstanceId": sqlRecoveryTarget, "DBDetails": names,
		}}}, len(input.InstanceIdSet) == 1 && input.InstanceIdSet[0] == sqlRecoveryTarget && input.Offset == 0 && input.Limit == 100
	case "RestoreInstance":
		token := f.operation.Load()
		if token == nil || input.InstanceId != f.id || input.TargetInstanceId != sqlRecoveryTarget ||
			!exactBackup || input.Type != 1 || len(input.RenameRestore) != 1 {
			return nil, false
		}
		hash := sha256.Sum256([]byte(sqlRecoveryDB))
		name := "cmp_" + *token + "_" + hex.EncodeToString(hash[:16])
		if input.RenameRestore[0].OldName != sqlRecoveryDB || input.RenameRestore[0].NewName != name {
			return nil, false
		}
		f.writes.Add(1)
		f.created.Store(&name)
		return map[string]any{"FlowId": sqlRecoveryFlow}, true
	case "DescribeRestoreTask":
		id := sqlRecoveryTarget
		if mode == sqlRecoveryWrongFlow {
			id = "mssql-unrelated"
		}
		return map[string]any{"TotalCount": 1, "Tasks": []any{map[string]any{
				"TargetInstanceId": id, "TargetRegion": f.region, "TargetType": 1, "RestoreType": 1,
				"FlowId": sqlRecoveryFlow, "RestoreId": 1, "Status": 2,
			}}}, input.InstanceId == f.id && input.TargetRegion == f.region && input.StartTime < input.EndTime &&
				input.TargetType == 1 && input.RestoreType == 1 && input.FlowId == sqlRecoveryFlow && input.Limit == 2 && input.Offset == 0
	default:
		return nil, false
	}
}
