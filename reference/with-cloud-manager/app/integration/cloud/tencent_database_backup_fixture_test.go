package cloudtest

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
)

const (
	tencentBackupReady = iota
	tencentBackupReplica
	tencentBackupWrongEvidence
	tencentBackupLostReceipt
)

const tencentBackupRequest = "0909498a-7bc0-440f-afbe-3d14817ead43"
const tencentBackupTaskID = "9007199254740993"
const tencentBackupPostgresID = "443c810b-53c6-5d8c-b6d2-1abbe5794529"
const tencentBackupNumericID = "9223372036854775791"

type tencentDatabaseBackupFixture struct {
	product, engine, instance, service, version, method, device string
	mode, writes, reads                                         atomic.Int32
	pendingOnce                                                 atomic.Bool
	marker                                                      atomic.Value
}

type tencentBackupFixtureRequest struct {
	InstanceId, DBInstanceId, BackupMethod, ManualBackupName, BackupName, FlowId string
	MinStartTime, MaxStartTime                                                   string
	Strategy, StorageStrategy                                                    *int
	Offset, Limit                                                                int
	InstanceIds, InstanceIdSet                                                   []string
	Filters                                                                      []struct {
		Name   string
		Values []string
	}
}

func (f *tencentDatabaseBackupFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	const region = "ap-guangzhou"
	var input tencentBackupFixtureRequest
	body, err := io.ReadAll(r.Body)
	if err != nil || json.Unmarshal(body, &input) != nil || r.Method != http.MethodPost || r.Header.Get("X-TC-Region") != region ||
		r.Header.Get("X-TC-Token") != fixtureLaunchSession || !validFixtureTencentSignature(r, body, fixtureLaunchKey, fixtureLaunchSecret) {
		t.Error("database backup request failed signature or region checks")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	send := func(value any) { testsupport.WriteJSON(t, w, map[string]any{"Response": value}) }
	action := r.Header.Get("X-TC-Action")
	if action == "GetCallerIdentity" && r.Host == "sts.tencentcloudapi.com" {
		send(map[string]string{"AccountId": "1000000000000002"})
		return
	}
	if r.Host != f.service+".tencentcloudapi.com" || r.Header.Get("X-TC-Version") != f.version {
		t.Errorf("unexpected database endpoint: %s, %s", r.Host, r.Header.Get("X-TC-Version"))
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch action {
	case "DescribeDBInstances":
		set, row, valid := f.describeSource(input, region)
		if !valid {
			t.Error("source instance read was not scoped")
		}
		send(map[string]any{"TotalCount": 1, set: []any{row}})
	case "CreateBackup", "CreateBaseBackup":
		f.writes.Add(1)
		receipt, valid := f.dispatch(action, input)
		if !valid {
			t.Error("incorrect native arguments for full database backup")
		}
		if f.mode.Load() == tencentBackupLostReceipt {
			panic(http.ErrAbortHandler)
		}
		receipt["RequestId"] = tencentBackupRequest
		send(receipt)
	case "DescribeBackups", "DescribeBaseBackups", "DescribeBackupByFlowId":
		f.reads.Add(1)
		evidence, valid := f.observe(action, input, region)
		if !valid {
			t.Error("incorrect native arguments for backup evidence")
		}
		send(evidence)
	default:
		t.Errorf("unexpected backup action %s", action)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *tencentDatabaseBackupFixture) describeSource(input tencentBackupFixtureRequest, region string) (string, map[string]any, bool) {
	replica := f.mode.Load() == tencentBackupReplica
	switch f.engine {
	case "mysql":
		role := 1
		if replica {
			role = 3
		}
		return "Items", map[string]any{"InstanceId": f.instance, "Region": region, "Status": 1, "TaskStatus": 0,
			"InstanceType": role, "DeviceType": f.device}, len(input.InstanceIds) == 1 && input.InstanceIds[0] == f.instance
	case "postgresql":
		role := "primary"
		if replica {
			role = "readonly"
		}
		return "DBInstanceSet", map[string]any{"DBInstanceId": f.instance, "Region": region, "DBInstanceStatus": "running",
			"DBInstanceType": role, "DBEngine": "postgresql"}, len(input.Filters) == 1 && input.hasFilter("db-instance-id", f.instance)
	default:
		role := "HA"
		if replica {
			role = "RO"
		}
		return "DBInstances", map[string]any{"InstanceId": f.instance, "Region": region, "Status": 2, "InstanceType": role,
			"BackupModel": "master_pkg"}, len(input.InstanceIdSet) == 1 && input.InstanceIdSet[0] == f.instance
	}
}

func (input tencentBackupFixtureRequest) hasFilter(key, value string) bool {
	for _, filter := range input.Filters {
		if filter.Name == key && len(filter.Values) == 1 && filter.Values[0] == value {
			return true
		}
	}
	return false
}

func (f *tencentDatabaseBackupFixture) dispatch(action string, input tencentBackupFixtureRequest) (map[string]any, bool) {
	switch f.engine {
	case "mysql":
		f.marker.Store(input.ManualBackupName)
		return map[string]any{"BackupId": json.Number(tencentBackupTaskID)}, action == "CreateBackup" &&
			input.InstanceId == f.instance && input.BackupMethod == strings.ToLower(f.method) && strings.HasPrefix(input.ManualBackupName, "cmp-rds-")
	case "postgresql":
		return map[string]any{"BaseBackupId": tencentBackupPostgresID}, action == "CreateBaseBackup" &&
			input.DBInstanceId == f.instance && input.BackupMethod == "physical"
	default:
		f.marker.Store(input.BackupName)
		return map[string]any{"FlowId": json.Number(tencentBackupTaskID)}, action == "CreateBackup" &&
			input.InstanceId == f.instance && strings.HasPrefix(input.BackupName, "cmp-rds-") &&
			input.Strategy != nil && *input.Strategy == 0 && input.StorageStrategy != nil && *input.StorageStrategy == 0
	}
}

func (f *tencentDatabaseBackupFixture) observe(action string, input tencentBackupFixtureRequest, region string) (map[string]any, bool) {
	stamp := time.Now().UTC().Format(time.RFC3339)
	instance := f.instance
	if f.mode.Load() == tencentBackupWrongEvidence {
		instance += "other"
	}
	pending := f.pendingOnce.CompareAndSwap(true, false)
	switch f.engine {
	case "mysql":
		status := "SUCCESS"
		if pending {
			status = "RUNNING"
		}
		backup := map[string]any{"BackupId": json.Number(tencentBackupNumericID), "ManualBackupName": f.marker.Load(),
			"InstanceId": instance, "Region": region, "Way": "manual", "Type": strings.ToLower(f.method), "Method": "full",
			"Status": status, "StartTime": stamp, "FinishTime": stamp, "InternetUrl": "fixture-never-expose"}
		return map[string]any{"Items": []any{backup}, "TotalCount": 1}, action == "DescribeBackups" &&
			input.InstanceId == f.instance && input.MinStartTime != "" && input.MaxStartTime != "" && input.Offset == 0
	case "postgresql":
		state := "finished"
		if pending {
			state = "running"
		}
		backup := map[string]any{"Id": tencentBackupPostgresID, "DBInstanceId": instance, "BackupMethod": "physical",
			"BackupMode": "manual", "State": state, "StartTime": stamp, "FinishTime": stamp}
		return map[string]any{"BaseBackupSet": []any{backup}, "TotalCount": 1}, action == "DescribeBaseBackups" &&
			len(input.Filters) == 2 && input.hasFilter("db-instance-id", f.instance) && input.hasFilter("base-backup-id", tencentBackupPostgresID)
	default:
		status := 1
		if pending {
			status = 0
		}
		return map[string]any{"Id": json.Number(tencentBackupNumericID), "InstanceId": instance, "BackupName": f.marker.Load(),
				"Strategy": 0, "BackupWay": 1, "Status": status, "StartTime": stamp, "EndTime": stamp, "ExternalAddr": "fixture-never-expose"},
			action == "DescribeBackupByFlowId" && input.InstanceId == f.instance && input.FlowId == tencentBackupTaskID
	}
}
