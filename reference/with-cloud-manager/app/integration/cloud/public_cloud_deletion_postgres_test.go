package cloudtest

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const fixtureDeletionReceipt = "fixture-delete-receipt"
const secondHuaweiDeletionDisk = "40000000-0000-4000-8000-000000000002"

const (
	deletionFixtureOff int32 = iota
	deletionFixtureUnsafe
	deletionFixtureIncomplete
	deletionFixtureLost
	deletionFixtureReady
)

type deletionFixture struct {
	deletionMode        atomic.Int32
	deletionWrites      atomic.Int32
	deletionDone        atomic.Bool
	deletionDiskMissing atomic.Bool
	deletionLedger      *sql.DB
}

func (f *powerFixture) exerciseDeletion(t *testing.T, db *sql.DB, store operations.Store, app http.Handler, scope identity.Scope, actor, reviewer string, enable *atomic.Bool) {
	t.Helper()
	ctx := t.Context()
	query := url.Values{"account": {f.provider}, "region": {f.region}, "asset_id": {f.instance}}
	request := httptest.NewRequest(http.MethodGet, operationsRouteForFixture+"/deletion-preview?"+query.Encode(), nil)
	request.Header.Set("Authorization", "Bearer "+actor)
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	var preview struct{ Data operations.DeletionPreview }
	supported := f.provider != provider.TencentCVM
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || response.Code != http.StatusOK ||
		preview.Data.ProviderSupported != supported || !preview.Data.ApprovalRequired ||
		preview.Data.AssetID != f.instance || preview.Data.OwnershipRevision != 1 {
		t.Fatalf("deletion preview: status %d, body %s, error %v", response.Code, response.Body, err)
	}
	submit := func(key string, code int) operations.Operation {
		t.Helper()
		return submitFixturePower(t, app, f.provider, f.region, f.instance, actor, "delete", f.provider+"-delete-"+key, code)
	}
	if !supported {
		submit("unsupported", http.StatusBadRequest)
		return
	}
	checkAsset := func(removed bool) {
		t.Helper()
		var actual bool
		err := db.QueryRowContext(ctx, `SELECT o.removed_at IS NOT NULL
			FROM cmp_inventory_objects AS o JOIN cmp_inventory_scopes AS s USING (scope_id)
			WHERE s.account_id=$1 AND o.external_id=$2 AND s.kind='instance'`, f.provider, f.instance).Scan(&actual)
		if err != nil || actual != removed {
			t.Fatalf("asset removed %t, want %t: %v", actual, removed, err)
		}
	}
	wait := func(id, state string, advance bool) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, actor, id, state, advance)
	}
	approve := func(op operations.Operation, writes int32) {
		t.Helper()
		if op.Status != "awaiting_approval" || f.deletionWrites.Load() != writes {
			t.Fatalf("delete was not held for approval: %+v", op)
		}
		if _, err := store.Approve(ctx, reviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}

	disabled := submit("disabled", http.StatusAccepted)
	approve(disabled, 0)
	if got := wait(disabled.ID, "failed", false); got.OutcomeReason != "provider_deletion_disabled" {
		t.Fatalf("default deletion guard: %+v", got)
	}
	enable.Store(true)
	for _, scenario := range []int32{deletionFixtureUnsafe, deletionFixtureIncomplete} {
		f.deletionMode.Store(scenario)
		op := submit(fmt.Sprintf("preflight-%d", scenario), http.StatusAccepted)
		approve(op, 0)
		if got := wait(op.ID, "failed", false); got.OutcomeReason != "deletion_preconditions_unconfirmed" || f.deletionWrites.Load() != 0 {
			t.Fatalf("unsafe or incomplete evidence reached dispatch: %+v", got)
		}
		checkAsset(false)
	}

	result, err := db.ExecContext(ctx, `INSERT INTO cmp_asset_management_modes(scope_id,external_id,mode)
		SELECT o.scope_id,o.external_id,'external' FROM cmp_inventory_objects AS o JOIN cmp_inventory_scopes AS s USING (scope_id)
		WHERE (s.tenant_id,s.account_id,s.region,s.kind,o.external_id)=('tenant',$1,$2,'volume',$3)`, f.provider, f.region, f.volumeID())
	if err != nil {
		t.Fatal(err)
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		t.Fatalf("protected preservation disk fixture missing: %d %v", count, err)
	}
	f.deletionMode.Store(deletionFixtureReady)
	protected := submit("externally-managed-disk", http.StatusAccepted)
	approve(protected, 0)
	if got := wait(protected.ID, "failed", false); got.OutcomeReason != "dispatch_unavailable" || f.deletionWrites.Load() != 0 {
		t.Fatalf("provider-confirmed protected disk did not block deletion: %+v", got)
	}
	checkAsset(false)
	dbtest.LegacyManagementMutation(t, db, "cmp_asset_management_modes", `DELETE FROM cmp_asset_management_modes WHERE external_id=$1`, f.volumeID())

	f.deletionMode.Store(deletionFixtureLost)
	if f.provider == provider.AlibabaECS {
		if _, err := db.ExecContext(ctx, `INSERT INTO cmp_operation_event_sinks(sink_id,tenant_id,project_id,endpoint_hash)
			VALUES ('alibaba-deletion','tenant','project',decode(repeat('00',32),'hex'))`); err != nil {
			t.Fatal(err)
		}
	}
	lost := submit("lost-response", http.StatusAccepted)
	approve(lost, 0)
	if f.provider == provider.AlibabaECS {
		f.recoverAlibabaDeletion(t, db, store, app, scope, actor, reviewer, lost.ID)
		checkAsset(true)
		return
	}
	review := wait(lost.ID, "needs_review", true)
	if review.OutcomeReason != "deletion_completion_requires_evidence" || review.ProviderRequestID != "" ||
		review.CanRetryDeletionObservation || !review.RequiresDeletionDiskObservation || f.deletionWrites.Load() != 1 {
		t.Fatalf("unconfirmed deletion: %+v", review)
	}
	var planEmpty bool
	if err := db.QueryRowContext(ctx, `SELECT disk_ids='[]'::jsonb FROM cmp_instance_deletion_preservation
		WHERE operation_id=$1`, lost.ID).Scan(&planEmpty); err != nil || !planEmpty {
		t.Fatalf("checked empty disk plan was not recorded: %t %v", planEmpty, err)
	}
	checkAsset(false)
	if _, err := store.Resolve(ctx, reviewer, scope, lost.ID, operations.Resolution{
		Decision: "failed", EvidenceRef: "fixture/remote-instance-retained",
	}); err != nil {
		t.Fatal(err)
	}
	checkAsset(false)

	f.deletionMode.Store(deletionFixtureReady)
	operation := submit("retained-disks", http.StatusAccepted)
	assertTransitionBlocked := func(state, reason string) {
		t.Helper()
		res, err := db.ExecContext(ctx, `UPDATE cmp_instance_operations SET status=$2,outcome_reason=$3 WHERE operation_id=$1`, operation.ID, state, reason)
		if err != nil {
			t.Fatal(err)
		}
		if count, err := res.RowsAffected(); err != nil || count != 0 {
			t.Fatalf("old worker bypassed evidence for %s: rows %d, error %v", state, count, err)
		}
	}
	assertTransitionBlocked("applying", "dispatch_recorded")
	assertTransitionBlocked("succeeded", "provider_deletion_confirmed")
	approve(operation, 1)
	got := wait(operation.ID, "observing", false)
	if got.ProviderRequestID != fixtureDeletionReceipt {
		t.Fatalf("missing Huawei job receipt: %+v", got)
	}
	waitPendingCloudObservation(t, db, operation.ID)
	checkAsset(false)
	assertTransitionBlocked("succeeded", "provider_deletion_confirmed")
	f.deletionDiskMissing.Store(true)
	f.deletionDone.Store(true)
	if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET attempts=max_attempts-1
		WHERE (tenant_id,id)=($1,$2)`, scope.Tenant, operation.ID); err != nil {
		t.Fatal(err)
	}
	pending := wait(operation.ID, "needs_review", true)
	if !pending.CanRetryDeletionObservation || !pending.RequiresDeletionDiskObservation ||
		pending.ProviderRequestID != fixtureDeletionReceipt || f.deletionWrites.Load() != 2 {
		t.Fatalf("Huawei deletion completed while a retained disk was missing or could not be resumed: %+v", pending)
	}
	checkAsset(false)
	if _, err := store.Resolve(ctx, reviewer, scope, operation.ID, operations.Resolution{
		Decision: "succeeded", EvidenceRef: "fixture/missing-huawei-disk", ProviderRequestID: fixtureDeletionReceipt,
	}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed missing retained disk: %v", err)
	}
	f.deletionDiskMissing.Store(false)
	resumed := resumeFixtureDeletion(t, app, reviewer, operation.ID, "fixture/huawei-deletion-job")
	if resumed.ProviderRequestID != fixtureDeletionReceipt {
		t.Fatalf("could not resume Huawei deletion from its original job: %+v", resumed)
	}
	var topic string
	if err := db.QueryRowContext(ctx, `SELECT topic FROM cmp_operation_tasks WHERE id=$1`, operation.ID).Scan(&topic); err != nil ||
		topic != "cmp.instance.huawei-deletion-observation.v1" {
		t.Fatalf("Huawei retry was not isolated from old workers: %q %v", topic, err)
	}
	final := wait(operation.ID, "succeeded", true)
	if final.OutcomeReason != "provider_deletion_confirmed" {
		t.Fatalf("Huawei job not confirmed: %+v", final)
	}
	checkAsset(true)
	var rounds int
	if err := db.QueryRowContext(ctx, `SELECT complete_rounds FROM cmp_instance_deletion_preservation WHERE operation_id=$1`, operation.ID).Scan(&rounds); err != nil || rounds != 2 {
		t.Fatalf("Huawei deletion finished without two complete reads: %d %v", rounds, err)
	}
	if f.deletionWrites.Load() != 2 {
		t.Fatalf("delete was sent %d times across two dispatched operations", f.deletionWrites.Load())
	}
}

func resumeFixtureDeletion(t *testing.T, app http.Handler, reviewer, id, evidence string) operations.Operation {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, operationsRouteForFixture+"/"+id+"/retry-observation",
		strings.NewReader(fmt.Sprintf(`{"evidence_ref":%q}`, evidence)))
	request.Header.Set("Authorization", "Bearer "+reviewer)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("deletion recovery returned %d: %s", response.Code, response.Body)
	}
	var recovered operations.Operation
	testsupport.DecodeProjectData(t, response, &recovered)
	if recovered.ID != id {
		t.Fatalf("deletion recovery returned another operation: %+v", recovered)
	}
	return recovered
}

const operationsRouteForFixture = "/v1/tenants/tenant/projects/project/instance-operations"

func (f *powerFixture) serveDeletion(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	mode := f.deletionMode.Load()
	if mode == deletionFixtureOff {
		return false
	}
	if f.provider == provider.AlibabaECS && r.Host == "ecs."+f.region+".aliyuncs.com" {
		f.serveAlibabaDeletion(t, w, r, mode)
		return true
	}
	if f.provider == provider.HuaweiECS && (r.Host == "ecs."+f.region+".myhuaweicloud.com" ||
		r.Host == "evs."+f.region+".myhuaweicloud.com") {
		f.serveHuaweiDeletion(t, w, r, mode)
		return true
	}
	return false
}

func (f *powerFixture) serveAlibabaDeletion(t *testing.T, w http.ResponseWriter, r *http.Request, mode int32) {
	t.Helper()
	q := r.URL.Query()
	action := r.Header.Get("X-ACS-Action")
	if r.Method != http.MethodPost || !validFixtureAlibabaSignature(r, f.key, f.secret) ||
		r.Header.Get("X-ACS-Security-Token") != f.session || r.Header.Get("X-ACS-Version") != "2014-05-26" {
		t.Error("invalid Alibaba deletion credentials or method")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	const zone = "cn-hangzhou-a"
	switch {
	case action == "DescribeInstances" && q.Get("InstanceIds") == fmt.Sprintf(`[%q]`, f.instance) && q.Get("RegionId") == f.region:
		rows := []any{}
		if !f.deletionDone.Load() {
			rows = append(rows, map[string]any{"InstanceId": f.instance, "RegionId": f.region, "ZoneId": zone,
				"Status": "Stopped", "InstanceChargeType": "PostPaid", "OperationLocks": map[string]any{"LockReason": []any{}}})
		}
		testsupport.WriteJSON(t, w, map[string]any{"Instances": map[string]any{"Instance": rows}})
	case action == "DescribeInstanceStatus" && q.Get("InstanceId.1") == f.instance && q.Get("RegionId") == f.region &&
		q.Get("PageNumber") == "1" && q.Get("PageSize") == "10":
		rows := []map[string]string{}
		if !f.deletionDone.Load() {
			rows = append(rows, map[string]string{"InstanceId": f.instance, "Status": "Stopped"})
		}
		testsupport.WriteJSON(t, w, map[string]any{"TotalCount": len(rows), "PageNumber": 1, "PageSize": 10,
			"InstanceStatuses": map[string]any{"InstanceStatus": rows}})
	case action == "DescribeDisks" && q.Get("InstanceId") == f.instance && q.Get("RegionId") == f.region &&
		q.Get("MaxResults") == "100" && !q.Has("DiskIds"):
		disk := func(id, kind string, release bool) map[string]any {
			return map[string]any{"DiskId": id, "RegionId": f.region, "ZoneId": zone, "Type": kind, "Category": "cloud_essd",
				"Status": "In_use", "InstanceId": f.instance, "MultiAttach": "Disabled", "DeleteWithInstance": release}
		}
		result := map[string]any{"Disks": map[string]any{"Disk": []any{
			disk("d-root", "system", false), disk(f.volumeID(), "data", mode == deletionFixtureUnsafe),
		}}}
		if mode == deletionFixtureIncomplete {
			result["NextToken"] = "next-page"
		}
		testsupport.WriteJSON(t, w, result)
	case action == "DescribeDisks" && q.Get("RegionId") == f.region && q.Get("MaxResults") == "100" &&
		q.Get("DiskIds") == fmt.Sprintf(`[%q,%q]`, "d-root", f.volumeID()) && !q.Has("InstanceId"):
		available := func(id string) map[string]any {
			return map[string]any{"DiskId": id, "RegionId": f.region, "ZoneId": zone, "Category": "cloud_essd",
				"Status": "Available", "MultiAttach": "Disabled", "DiskChargeType": "PostPaid"}
		}
		rows := []any{available("d-root")}
		if !f.deletionDiskMissing.Load() {
			rows = append(rows, available(f.volumeID()))
		}
		testsupport.WriteJSON(t, w, map[string]any{"Disks": map[string]any{"Disk": rows}})
	case action == "DeleteInstance" && q.Get("InstanceId") == f.instance && q.Get("Force") == "false" &&
		q.Get("TerminateSubscription") == "false":
		var captured bool
		err := f.deletionLedger.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT FROM cmp_instance_operations AS o
			JOIN cmp_instance_deletion_preservation AS p USING(operation_id)
			WHERE (o.tenant_id,o.project_id,o.account_id,o.region,o.external_id)=('tenant','project',$1,$2,$3)
			  AND o.status='applying' AND o.action='delete' AND p.zone=$4 AND p.disk_ids=jsonb_build_array('d-root'::text,$5::text))`,
			f.provider, f.region, f.instance, zone, f.volumeID()).Scan(&captured)
		if err != nil || !captured {
			t.Errorf("preservation evidence was not committed before dispatch: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		f.deletionWrites.Add(1)
		if mode == deletionFixtureLost {
			interruptFixtureResponse(t, w)
			return
		}
		testsupport.WriteJSON(t, w, map[string]string{"RequestId": fixtureDeletionReceipt})
	default:
		t.Errorf("unexpected Alibaba deletion API %q", action)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *powerFixture) serveHuaweiDeletion(t *testing.T, w http.ResponseWriter, r *http.Request, mode int32) {
	t.Helper()
	if r.Header.Get("X-Auth-Token") != f.token {
		t.Error("invalid Huawei deletion token")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	base := "/v1/" + f.project
	instance := base + "/cloudservers/" + f.instance
	const device = "/dev/vdb"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == instance:
		boot := "-1"
		if mode == deletionFixtureUnsafe {
			boot = "0"
		}
		volumes := []map[string]string{
			{"id": f.volumeID(), "device": device, "bootIndex": boot, "delete_on_termination": "false"},
			{"id": secondHuaweiDeletionDisk, "device": "/dev/vdc", "bootIndex": "-1", "delete_on_termination": "false"},
		}
		if mode == deletionFixtureLost {
			volumes = volumes[:0]
		}
		testsupport.WriteJSON(t, w, map[string]any{"server": map[string]any{
			"id": f.instance, "tenant_id": f.project, "status": "SHUTOFF", "locked": false,
			"OS-EXT-AZ:availability_zone": f.region + "a", "metadata": map[string]string{"charging_mode": "0"},
			"OS-EXT-SRV-ATTR:root_device_name": "/dev/vda", "os-extended-volumes:volumes_attached": volumes,
		}})
	case r.Method == http.MethodGet && r.URL.Path == instance+"/os-volume_attachments":
		rows := []any{
			map[string]string{"id": f.volumeID(), "volumeId": f.volumeID(), "serverId": f.instance, "device": device},
			map[string]string{"id": secondHuaweiDeletionDisk, "volumeId": secondHuaweiDeletionDisk, "serverId": f.instance, "device": "/dev/vdc"},
		}
		if mode == deletionFixtureIncomplete || mode == deletionFixtureLost {
			rows = rows[:0]
		}
		testsupport.WriteJSON(t, w, map[string]any{"volumeAttachments": rows})
	case r.Method == http.MethodPost && r.URL.Path == base+"/cloudservers/delete":
		var payload struct {
			Servers        []struct{ ID string }
			DeleteVolume   *bool `json:"delete_volume"`
			DeletePublicIP *bool `json:"delete_publicip"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Servers) != 1 ||
			payload.Servers[0].ID != f.instance || payload.DeleteVolume == nil || *payload.DeleteVolume ||
			payload.DeletePublicIP == nil || *payload.DeletePublicIP || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("invalid Huawei deletion request: %+v %v", payload, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var captured bool
		err := f.deletionLedger.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT FROM cmp_instance_operations AS o
			JOIN cmp_instance_deletion_preservation AS p USING(operation_id)
			WHERE (o.tenant_id,o.project_id,o.account_id,o.region,o.external_id)=('tenant','project',$1,$2,$3)
			  AND o.status='applying' AND o.action='delete' AND p.zone=$4
			  AND p.disk_ids=CASE WHEN $7::boolean THEN '[]'::jsonb ELSE jsonb_build_array($5::text,$6::text) END)`,
			f.provider, f.region, f.instance, f.region+"a", f.volumeID(), secondHuaweiDeletionDisk, mode == deletionFixtureLost).Scan(&captured)
		if err != nil || !captured {
			t.Errorf("Huawei disk plan was not committed before dispatch: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		f.deletionWrites.Add(1)
		if mode == deletionFixtureLost {
			interruptFixtureResponse(t, w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		testsupport.WriteJSON(t, w, map[string]string{"job_id": fixtureDeletionReceipt})
	case r.Method == http.MethodGet && r.URL.Path == base+"/jobs/"+fixtureDeletionReceipt:
		job := map[string]any{"job_id": fixtureDeletionReceipt, "job_type": "deleteVMs", "status": "RUNNING"}
		if f.deletionDone.Load() {
			job["status"] = "SUCCESS"
			job["entities"] = map[string]any{"sub_jobs_total": 1, "sub_jobs": []any{map[string]any{
				"job_type": "deleteVM", "status": "SUCCESS", "entities": map[string]string{"server_id": f.instance},
			}}}
		}
		testsupport.WriteJSON(t, w, job)
	case r.Method == http.MethodGet && r.Host == "evs."+f.region+".myhuaweicloud.com" &&
		(r.URL.Path == "/v2/"+f.project+"/cloudvolumes/"+f.volumeID() || r.URL.Path == "/v2/"+f.project+"/cloudvolumes/"+secondHuaweiDeletionDisk):
		id := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
		if id == secondHuaweiDeletionDisk && f.deletionDiskMissing.Load() {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		volume := map[string]any{
			"id": id, "os-vol-tenant-attr:tenant_id": f.project, "availability_zone": f.region + "a",
			"status": "available", "attachments": []any{},
		}
		if id == f.volumeID() {
			volume["status"], volume["multiattach"] = "in-use", true
			volume["attachments"] = []map[string]string{{"volume_id": id, "server_id": "00000000-0000-4000-8000-000000000002"}}
		}
		testsupport.WriteJSON(t, w, map[string]any{"volume": volume})
	default:
		t.Errorf("unexpected Huawei deletion API %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}
}
