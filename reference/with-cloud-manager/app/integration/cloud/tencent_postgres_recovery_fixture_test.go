package cloudtest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/provider"
)

const (
	postgresCloneSource = "postgres-recoverysource"
	postgresCloneTarget = "postgres-recoverytarget"
	postgresCloneBackup = "88d3a71e-b822-5728-9d41-d8cfc0d0556e"
	postgresCloneOrder  = "20211225711000768276461"
	postgresCloneKernel = "v16.8_r1.1"
)

const (
	postgresCloneNormal int32 = iota
	postgresCloneEncrypted
	postgresCloneUnavailable
	postgresCloneWrongOrder
	postgresCloneWrongTarget
	postgresCloneLostReceipt
	postgresCloneInsufficientStorage
)

type tencentPostgresRecoveryFixture struct {
	*databaseFixture
	spec         provider.DatabaseRecovery
	point        time.Time
	mode, writes atomic.Int32
	operation    atomic.Pointer[string]
	marker       atomic.Pointer[string]
}

type postgresCloneNativeInput struct {
	DBInstanceId, BackupSetId, RecoveryTargetTime string
	Name, SpecCode, VpcId, SubnetId               string
	Zone, DBEngine, DBMajorVersion, StorageType   string
	InstanceChargeType                            string
	Storage, Period, AutoRenewFlag, Limit         int
	ProjectId                                     *int
	DeletionProtection                            bool
	DealNames, SubnetIds, SecurityGroupIds        []string
	TagList                                       []struct{ TagKey, TagValue string }
	DBNodeSet                                     []struct{ Role, Zone string }
	Filters                                       []struct {
		Name   string
		Values []string
	}
}

func (f *tencentPostgresRecoveryFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	action := r.Header.Get("X-TC-Action")
	if action == "GetCallerIdentity" {
		f.serveDatabase(t, w, r)
		return
	}
	body, err := io.ReadAll(r.Body)
	service := "postgres"
	if action == "DescribeSubnets" {
		service = "vpc"
	}
	var input postgresCloneNativeInput
	if err != nil || json.Unmarshal(body, &input) != nil || r.Method != http.MethodPost ||
		r.Host != service+".tencentcloudapi.com" || r.URL.RequestURI() != "/" ||
		r.Header.Get("X-TC-Version") != "2017-03-12" || r.Header.Get("X-TC-Region") != f.region ||
		r.Header.Get("X-TC-Token") != fixtureLaunchSession || !validFixtureTencentSignature(r, body, fixtureLaunchKey, fixtureLaunchSecret) {
		t.Error("unexpected PostgreSQL recovery request scope or authorization")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	reply := func(payload map[string]any) { testsupport.WriteJSON(t, w, map[string]any{"Response": payload}) }
	mode := f.mode.Load()
	switch action {
	case "DescribeDBInstances":
		id := ""
		if len(input.Filters) == 1 && input.Filters[0].Name == "db-instance-id" && len(input.Filters[0].Values) == 1 {
			id = input.Filters[0].Values[0]
		}
		if (input.Limit != 2 && input.Limit != 50) || (id != f.id && (id != postgresCloneTarget || f.marker.Load() == nil)) {
			t.Error("PostgreSQL recovery queried an unbound instance")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reply(map[string]any{"DBInstanceSet": []any{f.instance(id, mode)}, "TotalCount": 1})
	case "DescribeAvailableRecoveryTime":
		if input.DBInstanceId != f.id {
			t.Error("PostgreSQL recovery range queried an unrelated source")
		}
		start, end := f.point.Add(-time.Minute), f.point.Add(time.Minute)
		if mode == postgresCloneUnavailable {
			start = f.point.Add(time.Second)
		}
		reply(map[string]any{"RecoveryBeginTime": f.stamp(start), "RecoveryEndTime": f.stamp(end)})
	case "DescribeBaseBackups":
		f.backups(t, input, mode, reply)
	case "DescribeEncryptionKeys":
		if input.DBInstanceId != f.id && input.DBInstanceId != postgresCloneTarget {
			t.Error("PostgreSQL encryption check queried an unrelated instance")
		}
		keys := []any{}
		if mode == postgresCloneEncrypted {
			keys = append(keys, map[string]any{"KeyId": "fixture-private-pg-key", "IsEnabled": 1})
		}
		reply(map[string]any{"EncryptionKeys": keys})
	case "DescribeCloneDBInstanceSpec":
		f.checkSelection(t, input)
		size := 30
		if mode == postgresCloneInsufficientStorage {
			size = f.spec.StorageGiB + 10
		}
		reply(map[string]any{"MinSpecCode": "pg.it.large4", "MinStorage": size})
	case "DescribeClasses":
		if input.DBEngine != "postgresql" || input.DBMajorVersion != "16" || input.Zone != f.spec.Zone || input.StorageType != f.spec.StorageType {
			t.Error("PostgreSQL recovery checked a different sales catalog")
		}
		reply(map[string]any{"ClassInfoSet": []any{
			map[string]any{"SpecCode": "pg.it.large4", "CPU": 2, "Memory": 4096, "MinStorage": 10, "MaxStorage": 6000},
			map[string]any{"SpecCode": f.spec.Flavor, "CPU": f.spec.CPU, "Memory": f.spec.MemoryMiB, "MinStorage": 10, "MaxStorage": 6000},
		}})
	case "DescribeSubnets":
		if len(input.SubnetIds) != 1 || input.SubnetIds[0] != f.spec.Subnet {
			t.Error("PostgreSQL recovery did not check the approved subnet")
		}
		reply(map[string]any{"TotalCount": 1, "SubnetSet": []any{map[string]any{
			"SubnetId": f.spec.Subnet, "VpcId": f.spec.VPC, "Zone": f.spec.Zone,
		}}})
	case "CloneDBInstance":
		f.clone(t, w, input, mode, reply)
	case "DescribeOrders":
		if len(input.DealNames) != 1 || input.DealNames[0] != postgresCloneOrder || f.marker.Load() == nil {
			t.Error("PostgreSQL recovery queried an unrelated order")
		}
		owner := f.account
		if mode == postgresCloneWrongOrder {
			owner = "100000000099"
		}
		reply(map[string]any{"TotalCount": 1, "Deals": []any{map[string]any{
			"DealName": postgresCloneOrder, "OwnerUin": owner, "Count": 1, "PayMode": 0, "DBInstanceIdSet": []string{postgresCloneTarget},
		}}})
	case "DescribeDBInstanceSecurityGroups":
		if input.DBInstanceId != postgresCloneTarget {
			t.Error("PostgreSQL observation checked security groups on the wrong instance")
		}
		reply(map[string]any{"SecurityGroupSet": []any{map[string]string{"SecurityGroupId": f.spec.SecurityGroup}}})
	default:
		t.Error("unexpected PostgreSQL recovery action", action)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *tencentPostgresRecoveryFixture) stamp(at time.Time) string {
	return at.In(time.FixedZone("fixture-cst", 8*60*60)).Format(time.DateTime)
}

func (f *tencentPostgresRecoveryFixture) backups(t *testing.T, input postgresCloneNativeInput, mode int32, reply func(map[string]any)) {
	t.Helper()
	wantFilterCount := 1
	if input.Limit == 2 {
		wantFilterCount++
	}
	if len(input.Filters) != wantFilterCount || input.Filters[0].Name != "db-instance-id" ||
		len(input.Filters[0].Values) != 1 || input.Filters[0].Values[0] != f.id ||
		(input.Limit == 2 && (input.Filters[1].Name != "base-backup-id" || len(input.Filters[1].Values) != 1 || input.Filters[1].Values[0] != postgresCloneBackup)) {
		t.Error("PostgreSQL backup lookup used the wrong filters")
	}
	expires := f.point.Add(24 * time.Hour)
	if mode == postgresCloneUnavailable {
		expires = f.point.Add(time.Minute)
	}
	reply(map[string]any{"TotalCount": 1, "BaseBackupSet": []any{map[string]any{
		"Id": postgresCloneBackup, "DBInstanceId": f.id, "BackupMethod": "physical", "BackupMode": "manual",
		"State": "finished", "StartTime": f.stamp(f.point.Add(-time.Minute)), "FinishTime": f.stamp(f.point),
		"ExpireTime": f.stamp(expires), "ExternalAddr": backupFixtureURL,
	}}})
}

func (f *tencentPostgresRecoveryFixture) checkSelection(t *testing.T, input postgresCloneNativeInput) {
	t.Helper()
	stamp := ""
	if f.spec.BackupID == "" {
		stamp = f.stamp(f.point)
	}
	if input.DBInstanceId != f.id || input.BackupSetId != f.spec.BackupID || input.RecoveryTargetTime != stamp {
		t.Error("PostgreSQL restore selection differed from the approved source and restore point")
	}
}

func (f *tencentPostgresRecoveryFixture) clone(t *testing.T, w http.ResponseWriter, input postgresCloneNativeInput, mode int32, reply func(map[string]any)) {
	t.Helper()
	f.checkSelection(t, input)
	if input.Name != f.spec.Name || input.SpecCode != f.spec.Flavor || input.VpcId != f.spec.VPC || input.SubnetId != f.spec.Subnet ||
		input.InstanceChargeType != "POSTPAID_BY_HOUR" || input.Storage != f.spec.StorageGiB || input.Period != 1 ||
		input.AutoRenewFlag != 0 || input.ProjectId == nil || *input.ProjectId != 7 || !input.DeletionProtection ||
		len(input.SecurityGroupIds) != 1 || input.SecurityGroupIds[0] != f.spec.SecurityGroup ||
		len(input.DBNodeSet) != 2 || input.DBNodeSet[0].Role != "Primary" || input.DBNodeSet[1].Role != "Standby" ||
		input.DBNodeSet[0].Zone != f.spec.Zone || input.DBNodeSet[1].Zone != f.spec.Zone {
		t.Error("PostgreSQL clone did not pin the approved topology or protections")
	}
	op := f.operation.Load()
	selection := f.spec.BackupID
	if selection == "" {
		selection = f.point.UTC().Format(time.RFC3339)
	}
	if op == nil || len(input.TagList) != 1 || input.TagList[0].TagKey != tencentRecoveryTag {
		t.Error("missing operation marker")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	marker := fmt.Sprintf("%x", sha256.Sum256([]byte(tencentRecoveryTag+"\x00"+f.vendor+"\x00"+f.account+"\x00"+
		f.region+"\x00"+*op+"\x00"+f.id+"\x00"+selection)))
	if marker != input.TagList[0].TagValue {
		t.Error("clone did not bind its operation marker to the exact restore selection")
	}
	f.writes.Add(1)
	f.marker.Store(&marker)
	if mode == postgresCloneLostReceipt {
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
	reply(map[string]any{"RequestId": "fixture-postgres-clone-request", "DealName": postgresCloneOrder, "DBInstanceId": postgresCloneTarget})
}

func (f *tencentPostgresRecoveryFixture) instance(id string, mode int32) map[string]any {
	result := f.databaseRow(provider.TencentPostgreSQL, id, "source-db", "16.8", f.region)
	result["DBInstanceType"], result["DBInstanceVersion"], result["ProjectId"] = "primary", "standard", 7
	result["DBMajorVersion"], result["DBKernelVersion"] = "16", postgresCloneKernel
	if id == f.id {
		return result
	}
	result["DBInstanceName"], result["VpcId"], result["SubnetId"], result["Zone"] = f.spec.Name, f.spec.VPC, f.spec.Subnet, f.spec.Zone
	result["PayType"], result["DeletionProtection"] = "postpaid", true
	result["DBInstanceStorage"], result["DBInstanceCpu"], result["DBInstanceMemory"] = f.spec.StorageGiB, f.spec.CPU, f.spec.MemoryMiB/1024
	result["DBInstanceClass"], result["DBInstanceStorageType"] = f.spec.Flavor, f.spec.StorageType
	result["DBNodeSet"] = []map[string]string{{"Role": "Primary", "Zone": f.spec.Zone}, {"Role": "Standby", "Zone": f.spec.Zone}}
	result["TagList"] = []map[string]string{{"TagKey": tencentRecoveryTag, "TagValue": *f.marker.Load()}}
	endpoints := []map[string]string{{"NetType": "private", "Status": "opened", "Ip": "10.0.0.7", "ProtocolType": "postgresql",
		"Address": fixtureDatabaseHost, "VpcId": f.spec.VPC, "SubnetId": f.spec.Subnet}}
	if mode == postgresCloneWrongTarget {
		endpoints = append(endpoints, map[string]string{"NetType": "public", "Status": "opening"})
	}
	result["DBInstanceNetInfo"] = endpoints
	return result
}
