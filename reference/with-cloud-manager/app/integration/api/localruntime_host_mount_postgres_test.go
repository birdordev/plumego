package apitest

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceLinuxHostMountControl(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	actors["second-admin"] = strings.Repeat("partition-test-second-admin-", 2)
	credential := sha256.Sum256([]byte(actors["second-admin"]))
	diagnosticExec(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','second-admin','service','test','second-admin');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
		VALUES ('tenant','project','second-admin','admin')`)
	diagnosticExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','second-admin',statement_timestamp()+interval '1 hour')`, credential[:])
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	const host = "linux-host:12345678-abcd-4321-8000-000000000001"
	const operations = diagnosticsSite + "/operations"
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	planFor := func(action, baseline string) localruntime.OperationPlan {
		p := localruntime.OperationPlan{Kind: "site-mount", Target: "data-volume", Action: action,
			Resource: host, Version: "ext4", Source: "7:3", Generation: strings.Repeat("a", 64),
			ArtifactSHA256: strings.Repeat("b", 64), BaselineSHA256: strings.Repeat(baseline, 64), Manifest: `{"read_only":false}`}
		if action == "grow-filesystem" || action == "grow-partition" || action == "grow-partition-online" || action == "refresh-partition-capacity" || action == "grow-logical-volume" || action == "grow-physical-volume" {
			p.Manifest = `{"before_bytes":33554432,"target_bytes":100663296}`
		}
		if action == "initialize-physical-volume" || action == "attach-physical-volume" || action == "detach-physical-volume" {
			p.Manifest = `{"device_bytes":134217728}`
		}
		if action == "create-volume-group" || action == "retire-volume-group" {
			p.Target, p.Version, p.Source = "data-group", "lvm2", ""
			p.Manifest = `{"device_count":2,"device_bytes":201326592,"extent_bytes":4194304}`
		}
		if action == "create-thin-volume" {
			p.Target, p.Version, p.Source = "data-group", "lvm2", ""
			p.Manifest = `{"name":"tenant-data","pool":"data-pool","size_bytes":16777216}`
		}
		if action == "grow-thin-pool" {
			p.Target, p.Version, p.Source = "data-group", "lvm2", ""
			p.Manifest = `{"pool":"data-pool","data_before_bytes":134217728,"data_target_bytes":201326592,"metadata_before_bytes":8388608,"metadata_target_bytes":16777216}`
		}
		if action == "create-thin-pool" {
			p.Target, p.Version, p.Source = "data-group", "lvm2", ""
			p.Manifest = `{"pool":"data-pool","data_bytes":134217728,"metadata_bytes":8388608,"chunk_bytes":131072}`
		}
		if action == "retire-thin-pool" {
			p.Target, p.Version, p.Source = "data-group", "lvm2", ""
			p.Manifest = `{"pool":"data-pool","uuid":"AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG","data_uuid":"BBBBBB-bbbb-cccc-dddd-eeee-ffff-GGGGGG","metadata_uuid":"CCCCCC-bbbb-cccc-dddd-eeee-ffff-GGGGGG","data_bytes":134217728,"metadata_bytes":8388608}`
		}
		if action == "create-thin-snapshot" {
			p.Target, p.Version, p.Source = "data-group", "lvm2", ""
			p.Manifest = `{"name":"point-in-time","pool":"data-pool","pool_uuid":"AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG","origin":"original","origin_uuid":"BBBBBB-bbbb-cccc-dddd-eeee-ffff-GGGGGG","size_bytes":16777216}`
		}
		if action == "restore-thin-snapshot" {
			p.Target, p.Version, p.Source = "data-group", "lvm2", ""
			p.Manifest = `{"name":"restored-data","pool":"data-pool","pool_uuid":"AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG","origin":"point-in-time","origin_uuid":"BBBBBB-bbbb-cccc-dddd-eeee-ffff-GGGGGG","size_bytes":16777216,"restore":true}`
		}
		if action == "retire-thin-snapshot" {
			p.Target, p.Version, p.Source = "data-group", "lvm2", ""
			deadline := "2020-01-01T00:00:00Z"
			if baseline == "d" {
				deadline = "2100-01-01T00:00:00Z"
			}
			p.Manifest = fmt.Sprintf(`{"name":"retained-point","uuid":"BBBBBB-bbbb-cccc-dddd-eeee-ffff-GGGGGG","pool":"data-pool","pool_uuid":"AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG","retain_until":"%s","size_bytes":16777216}`, deadline)
		}
		if action == "restore-thin-cross-pool" {
			p.Target, p.Version, p.Source = "data-group", "lvm2", ""
			p.Manifest = `{"name":"restored","source":"recovery-point","source_uuid":"AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG","source_pool":"source-pool","source_pool_uuid":"BBBBBB-bbbb-cccc-dddd-eeee-ffff-GGGGGG","target_pool":"target-pool","target_pool_uuid":"CCCCCC-bbbb-cccc-dddd-eeee-ffff-GGGGGG","size_bytes":16777216}`
			if baseline == "a" || baseline == "b" {
				group := "backup-group"
				if baseline == "b" {
					group = "other-group"
				}
				p.Manifest = strings.TrimSuffix(p.Manifest, "}") + fmt.Sprintf(`,"source_group":"%s","source_group_uuid":"DDDDDD-bbbb-cccc-dddd-eeee-ffff-GGGGGG"}`, group)
			}
		}
		p.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{p.Kind, p.Resource, p.Target, p.Action,
			p.Source, p.Version, p.Generation, p.ArtifactSHA256, p.BaselineSHA256, p.Manifest}, "\x00"))))
		return p
	}
	publish := func(sequence int64, plan localruntime.OperationPlan) {
		t.Helper()
		slot := localruntime.HostMount{State: "absent", Plan: &plan}
		switch plan.Action {
		case "enable-mount-at-boot":
			slot.Plan, slot.Boot, slot.BootPlan = nil, "disabled", &plan
		case "disable-mount-at-boot":
			slot.Plan, slot.Boot, slot.BootPlan = nil, "enabled", &plan
		case "grow-partition":
			slot.Plan, slot.Growth, slot.GrowthPlan = nil, "ready", &plan
		case "initialize-physical-volume", "attach-physical-volume", "detach-physical-volume":
			readOnly := false
			slot.State, slot.Filesystem, slot.Number, slot.ReadOnly = "mounted", "ext4", "252:0", &readOnly
			slot.Plan, slot.MembershipPlan = nil, &plan
			slot.Membership = "detached"
			if plan.Action == "initialize-physical-volume" {
				slot.Membership = "uninitialized"
			}
			if plan.Action == "detach-physical-volume" {
				slot.Membership = "attached"
			}
		case "unmount", "grow-filesystem", "grow-partition-online", "refresh-partition-capacity", "grow-logical-volume", "grow-physical-volume":
			readOnly := false
			slot.State, slot.Filesystem, slot.Number, slot.ReadOnly = "mounted", "ext4", plan.Source, &readOnly
			if plan.Action != "unmount" {
				slot.Plan, slot.Growth, slot.GrowthPlan = nil, "ready", &plan
			}
		}
		storage := &localruntime.HostStorage{Devices: map[string]*localruntime.HostBlockDevice{},
			Mounts: map[string]localruntime.HostMount{plan.Target: slot}}
		if plan.Action == "create-volume-group" || plan.Action == "retire-volume-group" {
			state := "absent"
			if plan.Action == "retire-volume-group" {
				state = "present"
			}
			storage.Mounts = map[string]localruntime.HostMount{}
			storage.VolumeGroups = map[string]localruntime.HostVolumeGroup{plan.Target: {State: state, Plan: &plan}}
		}
		if plan.Action == "create-thin-volume" {
			storage.Mounts = map[string]localruntime.HostMount{}
			storage.VolumeGroups = map[string]localruntime.HostVolumeGroup{plan.Target: {State: "in-use",
				ThinVolumes: map[string]localruntime.HostThinVolume{"tenant-data": {
					State: "ready", Pool: "data-pool", SizeBytes: 16777216, Plan: &plan,
				}},
			}}
		}
		if plan.Action == "grow-thin-pool" {
			storage.Mounts = map[string]localruntime.HostMount{}
			storage.VolumeGroups = map[string]localruntime.HostVolumeGroup{plan.Target: {State: "in-use",
				ThinPools: map[string]localruntime.HostThinPool{"data-pool": {
					State: "ready", DataBytes: 134217728, MetadataBytes: 8388608, Plan: &plan,
				}},
			}}
		}
		if plan.Action == "create-thin-pool" {
			storage.Mounts = map[string]localruntime.HostMount{}
			storage.VolumeGroups = map[string]localruntime.HostVolumeGroup{plan.Target: {State: "present",
				ThinPools: map[string]localruntime.HostThinPool{"data-pool": {State: "absent", Plan: &plan}},
			}}
		}
		if plan.Action == "retire-thin-pool" {
			storage.Mounts = map[string]localruntime.HostMount{}
			storage.VolumeGroups = map[string]localruntime.HostVolumeGroup{plan.Target: {State: "in-use",
				ThinPools: map[string]localruntime.HostThinPool{"data-pool": {State: "ready",
					UUID: "AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG", DataBytes: 134217728, MetadataBytes: 8388608, Plan: &plan}},
			}}
		}
		if plan.Action == "create-thin-snapshot" {
			storage.Mounts = map[string]localruntime.HostMount{}
			storage.VolumeGroups = map[string]localruntime.HostVolumeGroup{plan.Target: {State: "in-use",
				ThinSnapshots: map[string]localruntime.HostThinSnapshot{"point-in-time": {State: "ready",
					Pool: "data-pool", Origin: "original", SizeBytes: 16777216, Plan: &plan}},
			}}
		}
		if plan.Action == "restore-thin-snapshot" {
			storage.Mounts = map[string]localruntime.HostMount{}
			storage.VolumeGroups = map[string]localruntime.HostVolumeGroup{plan.Target: {State: "in-use",
				ThinSnapshots: map[string]localruntime.HostThinSnapshot{"restored-data": {State: "ready",
					Pool: "data-pool", Origin: "point-in-time", SizeBytes: 16777216, Restore: true, Plan: &plan}},
			}}
		}
		if plan.Action == "retire-thin-snapshot" {
			deadline := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
			if strings.Contains(plan.Manifest, "2100-01-01") {
				deadline = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
			}
			storage.Mounts = map[string]localruntime.HostMount{}
			storage.VolumeGroups = map[string]localruntime.HostVolumeGroup{plan.Target: {State: "in-use",
				SnapshotRetention: map[string]localruntime.HostSnapshotRetention{"retained-point": {State: "ready",
					UUID: "BBBBBB-bbbb-cccc-dddd-eeee-ffff-GGGGGG", Pool: "data-pool", RetainUntil: deadline, SizeBytes: 16777216, Plan: &plan}},
			}}
		}
		if plan.Action == "restore-thin-cross-pool" {
			entry := localruntime.HostCrossPoolRestore{State: "ready", Source: "recovery-point",
				SourcePool: "source-pool", TargetPool: "target-pool", SizeBytes: 16777216, Plan: &plan}
			if strings.Contains(plan.Manifest, `"source_group":"backup-group"`) {
				entry.SourceGroup = "backup-group"
			}
			if plan.SHA256 == "" {
				entry.State, entry.Plan = "incomplete", nil
			}
			storage.Mounts = map[string]localruntime.HostMount{}
			storage.VolumeGroups = map[string]localruntime.HostVolumeGroup{plan.Target: {State: "in-use",
				CrossPoolRestores: map[string]localruntime.HostCrossPoolRestore{"restored": entry}}}
		}
		resources := []localruntime.Resource{{ID: host, Kind: "linux-host", Name: "fixture", State: "running",
			Host:        &localruntime.HostDetails{Storage: storage},
			Utilization: &localruntime.Utilization{Source: "linux-proc", MeasuredAt: time.Now().UTC(), WindowMS: 350},
		}}
		send("PUT", diagnosticsSite+"/observation", "agent",
			workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: &resources}), 200, nil)
	}
	submit := func(id, actor string, plan localruntime.OperationPlan, code int) {
		t.Helper()
		send("POST", operations, actor, workspaceJSON(t, localruntime.OperationInput{ID: id, Plan: plan}), code, nil)
	}
	review := func(id, actor, sha string, code int) {
		t.Helper()
		send("PUT", operations+"/"+id+"/review", actor,
			workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: sha}), code, nil)
	}
	claim := func(id string) localruntime.OperationWork {
		t.Helper()
		var work localruntime.OperationWork
		send("POST", diagnosticsSite+"/operation-claim?mode=target", "agent", "", 200, &work)
		if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != id || work.Lease == "" {
			t.Fatalf("wrong claimed mount operation: %+v", work)
		}
		return work
	}
	plan := planFor("mount", "c")
	publish(1, plan)
	submit("viewer", "viewer", plan, 403)
	submit("forged", "admin", planFor("mount", "d"), 409)
	submit("candidate", "admin", plan, 201)
	review("candidate", "admin", plan.SHA256, 403)
	review("candidate", "reviewer", plan.SHA256, 200)
	var legacy localruntime.OperationWork
	send("POST", diagnosticsSite+"/operation-claim", "agent", "", 200, &legacy)
	if legacy.Mode != "idle" {
		t.Fatal("legacy worker claimed a managed mount")
	}
	work := claim("candidate")
	path := operations + "/candidate"
	authorize := func(p localruntime.OperationPlan, code int) {
		t.Helper()
		send("POST", path+"/authorize", "agent", workspaceJSON(t, map[string]string{"lease": work.Lease, "sha256": p.SHA256}), code, nil)
	}
	receipt := func(p localruntime.OperationPlan, status, state string, code int) {
		t.Helper()
		send("PUT", path+"/receipt", "agent", workspaceJSON(t, map[string]string{"lease": work.Lease,
			"sha256": p.SHA256, "status": status, "state": state}), code, nil)
	}
	receipt(plan, "succeeded", "volume_mounted", 409)
	next := planFor("mount", "d")
	publish(2, next)
	authorize(plan, 409)
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET claim_until=statement_timestamp()-interval '1 second' WHERE operation_id='candidate'`)
	work = localruntime.OperationWork{}
	send("POST", diagnosticsSite+"/operation-claim?mode=target", "agent", "", 200, &work)
	if work.Mode != "observe" || work.Operation == nil || work.Operation.WriteAuthorizedAt != nil {
		t.Fatalf("wrong reconciliation: %+v", work)
	}
	receipt(plan, "rejected", "mount_not_dispatched", 200)
	submit("mount-now", "admin", next, 201)
	review("mount-now", "reviewer", next.SHA256, 200)
	work, path = claim("mount-now"), operations+"/mount-now"
	authorize(next, 200)
	receipt(next, "succeeded", "volume_unmounted", 409)
	receipt(next, "succeeded", "volume_mounted", 200)
	unmount := planFor("unmount", "e")
	publish(3, unmount)
	submit("unmount-now", "admin", unmount, 201)
	review("unmount-now", "reviewer", unmount.SHA256, 200)
	work, path = claim("unmount-now"), operations+"/unmount-now"
	authorize(unmount, 200)
	receipt(unmount, "succeeded", "volume_unmounted", 200)
	enable := planFor("enable-mount-at-boot", "f")
	publish(4, enable)
	submit("enable-boot", "admin", enable, 201)
	review("enable-boot", "reviewer", enable.SHA256, 200)
	work, path = claim("enable-boot"), operations+"/enable-boot"
	authorize(enable, 200)
	receipt(enable, "succeeded", "volume_mounted", 409)
	receipt(enable, "succeeded", "mount_boot_enabled", 200)
	disable := planFor("disable-mount-at-boot", "1")
	publish(5, disable)
	submit("disable-boot", "admin", disable, 201)
	review("disable-boot", "reviewer", disable.SHA256, 200)
	work, path = claim("disable-boot"), operations+"/disable-boot"
	authorize(disable, 200)
	receipt(disable, "succeeded", "mount_boot_enabled", 409)
	receipt(disable, "succeeded", "mount_boot_disabled", 200)
	grow := planFor("grow-filesystem", "2")
	publish(6, grow)
	submit("grow-volume", "viewer", grow, 403)
	submit("grow-volume", "admin", grow, 201)
	review("grow-volume", "admin", grow.SHA256, 403)
	review("grow-volume", "reviewer", grow.SHA256, 200)
	work, path = claim("grow-volume"), operations+"/grow-volume"
	authorize(grow, 200)
	receipt(grow, "succeeded", "volume_mounted", 409)
	receipt(grow, "succeeded", "volume_grown", 200)
	partition := planFor("grow-partition", "3")
	publish(7, partition)
	submit("grow-partition", "viewer", partition, 403)
	submit("grow-partition", "admin", partition, 201)
	review("grow-partition", "admin", partition.SHA256, 403)
	review("grow-partition", "reviewer", partition.SHA256, 200)
	work, path = claim("grow-partition"), operations+"/grow-partition"
	authorize(partition, 200)
	receipt(partition, "succeeded", "volume_grown", 409)
	receipt(partition, "succeeded", "partition_grown", 200)
	online := planFor("grow-partition-online", "4")
	publish(8, online)
	submit("grow-online", "viewer", online, 403)
	submit("grow-online", "admin", online, 201)
	review("grow-online", "admin", online.SHA256, 403)
	review("grow-online", "reviewer", online.SHA256, 200)
	work, path = claim("grow-online"), operations+"/grow-online"
	authorize(online, 200)
	receipt(online, "succeeded", "volume_grown", 409)
	receipt(online, "uncertain", "unverified", 200)
	refresh := planFor("refresh-partition-capacity", "5")
	publish(9, refresh)
	submit("refresh", "viewer", refresh, 403)
	submit("refresh", "admin", refresh, 201)
	review("refresh", "admin", refresh.SHA256, 403)
	review("refresh", "reviewer", refresh.SHA256, 200)
	var blocked localruntime.OperationWork
	send("POST", diagnosticsSite+"/operation-claim?mode=target", "agent", "", 200, &blocked)
	if blocked.Mode != "idle" {
		t.Fatalf("refresh overtook an unresolved write: %+v", blocked)
	}
	abandon := workspaceJSON(t, localruntime.OperationReview{Action: "abandon", SHA256: online.SHA256})
	send("PUT", path+"/review", "reviewer", abandon, 403, nil)
	send("PUT", path+"/review", "second-admin", abandon, 409, nil)
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET claim_until=statement_timestamp()-interval '1 second' WHERE operation_id='grow-online'`)
	send("PUT", path+"/review", "admin", abandon, 409, nil)
	send("PUT", path+"/review", "second-admin", abandon, 200, nil)
	work, path = claim("refresh"), operations+"/refresh"
	authorize(refresh, 200)
	receipt(refresh, "succeeded", "partition_grown", 409)
	receipt(refresh, "succeeded", "partition_capacity_refreshed", 200)
	logical := planFor("grow-logical-volume", "6")
	publish(10, logical)
	submit("grow-lvm", "admin", logical, 201)
	review("grow-lvm", "admin", logical.SHA256, 403)
	review("grow-lvm", "reviewer", logical.SHA256, 200)
	work, path = claim("grow-lvm"), operations+"/grow-lvm"
	authorize(logical, 200)
	receipt(logical, "succeeded", "volume_grown", 409)
	receipt(logical, "succeeded", "logical_volume_grown", 200)
	physical := planFor("grow-physical-volume", "7")
	publish(11, physical)
	submit("grow-pv", "admin", physical, 201)
	review("grow-pv", "admin", physical.SHA256, 403)
	review("grow-pv", "reviewer", physical.SHA256, 200)
	work, path = claim("grow-pv"), operations+"/grow-pv"
	authorize(physical, 200)
	receipt(physical, "succeeded", "logical_volume_grown", 409)
	receipt(physical, "succeeded", "physical_volume_grown", 200)
	attach := planFor("attach-physical-volume", "8")
	publish(12, attach)
	submit("attach-pv", "viewer", attach, 403)
	submit("attach-pv", "admin", attach, 201)
	review("attach-pv", "admin", attach.SHA256, 403)
	review("attach-pv", "reviewer", attach.SHA256, 200)
	work, path = claim("attach-pv"), operations+"/attach-pv"
	authorize(attach, 200)
	receipt(attach, "succeeded", "physical_volume_detached", 409)
	receipt(attach, "succeeded", "physical_volume_attached", 200)
	detach := planFor("detach-physical-volume", "9")
	publish(13, detach)
	submit("detach-pv", "admin", detach, 201)
	review("detach-pv", "reviewer", detach.SHA256, 200)
	work, path = claim("detach-pv"), operations+"/detach-pv"
	authorize(detach, 200)
	receipt(detach, "succeeded", "physical_volume_attached", 409)
	receipt(detach, "succeeded", "physical_volume_detached", 200)
	initialize := planFor("initialize-physical-volume", "a")
	publish(14, initialize)
	submit("initialize-pv", "viewer", initialize, 403)
	submit("initialize-pv", "admin", initialize, 201)
	review("initialize-pv", "admin", initialize.SHA256, 403)
	review("initialize-pv", "reviewer", initialize.SHA256, 200)
	work, path = claim("initialize-pv"), operations+"/initialize-pv"
	authorize(initialize, 200)
	receipt(initialize, "succeeded", "physical_volume_attached", 409)
	receipt(initialize, "succeeded", "physical_volume_initialized", 200)
	create := planFor("create-volume-group", "b")
	publish(15, create)
	submit("vg-create", "viewer", create, 403)
	submit("vg-create", "admin", create, 201)
	review("vg-create", "admin", create.SHA256, 403)
	review("vg-create", "reviewer", create.SHA256, 200)
	work, path = claim("vg-create"), operations+"/vg-create"
	authorize(create, 200)
	receipt(create, "succeeded", "volume_group_retired", 409)
	receipt(create, "succeeded", "volume_group_created", 200)
	retire := planFor("retire-volume-group", "c")
	publish(16, retire)
	submit("vg-retire", "admin", retire, 201)
	review("vg-retire", "reviewer", retire.SHA256, 200)
	work, path = claim("vg-retire"), operations+"/vg-retire"
	authorize(retire, 200)
	receipt(retire, "succeeded", "volume_group_created", 409)
	receipt(retire, "succeeded", "volume_group_retired", 200)
	thin := planFor("create-thin-volume", "d")
	publish(17, thin)
	submit("thin-create", "viewer", thin, 403)
	submit("thin-create", "admin", planFor("create-thin-volume", "e"), 409)
	submit("thin-create", "admin", thin, 201)
	review("thin-create", "admin", thin.SHA256, 403)
	review("thin-create", "reviewer", thin.SHA256, 200)
	work, path = claim("thin-create"), operations+"/thin-create"
	authorize(thin, 200)
	receipt(thin, "succeeded", "volume_group_created", 409)
	receipt(thin, "succeeded", "thin_volume_created", 200)
	pool := planFor("grow-thin-pool", "e")
	publish(18, pool)
	submit("pool-grow", "viewer", pool, 403)
	submit("pool-grow", "admin", planFor("grow-thin-pool", "f"), 409)
	submit("pool-grow", "admin", pool, 201)
	review("pool-grow", "admin", pool.SHA256, 403)
	review("pool-grow", "reviewer", pool.SHA256, 200)
	work, path = claim("pool-grow"), operations+"/pool-grow"
	authorize(pool, 200)
	receipt(pool, "succeeded", "thin_volume_created", 409)
	receipt(pool, "succeeded", "thin_pool_grown", 200)
	newPool := planFor("create-thin-pool", "f")
	publish(19, newPool)
	submit("pool-create", "viewer", newPool, 403)
	submit("pool-create", "admin", planFor("create-thin-pool", "a"), 409)
	submit("pool-create", "admin", newPool, 201)
	review("pool-create", "admin", newPool.SHA256, 403)
	review("pool-create", "reviewer", newPool.SHA256, 200)
	work, path = claim("pool-create"), operations+"/pool-create"
	authorize(newPool, 200)
	receipt(newPool, "succeeded", "thin_pool_grown", 409)
	receipt(newPool, "succeeded", "thin_pool_created", 200)
	poolRetire := planFor("retire-thin-pool", "a")
	publish(20, poolRetire)
	submit("pool-retire", "viewer", poolRetire, 403)
	submit("pool-retire", "admin", planFor("retire-thin-pool", "b"), 409)
	submit("pool-retire", "admin", poolRetire, 201)
	review("pool-retire", "admin", poolRetire.SHA256, 403)
	review("pool-retire", "reviewer", poolRetire.SHA256, 200)
	work, path = claim("pool-retire"), operations+"/pool-retire"
	authorize(poolRetire, 200)
	receipt(poolRetire, "succeeded", "thin_pool_created", 409)
	receipt(poolRetire, "succeeded", "thin_pool_retired", 200)
	snapshot := planFor("create-thin-snapshot", "b")
	publish(21, snapshot)
	submit("thin-snapshot", "viewer", snapshot, 403)
	submit("thin-snapshot", "admin", planFor("create-thin-snapshot", "c"), 409)
	submit("thin-snapshot", "admin", snapshot, 201)
	review("thin-snapshot", "admin", snapshot.SHA256, 403)
	review("thin-snapshot", "reviewer", snapshot.SHA256, 200)
	work, path = claim("thin-snapshot"), operations+"/thin-snapshot"
	authorize(snapshot, 200)
	receipt(snapshot, "succeeded", "thin_volume_created", 409)
	receipt(snapshot, "succeeded", "thin_snapshot_created", 200)
	restore := planFor("restore-thin-snapshot", "c")
	publish(22, restore)
	submit("thin-restore", "viewer", restore, 403)
	submit("thin-restore", "admin", planFor("restore-thin-snapshot", "d"), 409)
	submit("thin-restore", "admin", restore, 201)
	review("thin-restore", "admin", restore.SHA256, 403)
	review("thin-restore", "reviewer", restore.SHA256, 200)
	work, path = claim("thin-restore"), operations+"/thin-restore"
	authorize(restore, 200)
	receipt(restore, "succeeded", "thin_snapshot_created", 409)
	receipt(restore, "succeeded", "thin_snapshot_restored", 200)
	protected := planFor("retire-thin-snapshot", "d")
	publish(23, protected)
	submit("retention-protected", "admin", protected, 409)
	expired := planFor("retire-thin-snapshot", "e")
	publish(24, expired)
	submit("retention-expired", "viewer", expired, 403)
	submit("retention-expired", "admin", expired, 201)
	review("retention-expired", "admin", expired.SHA256, 403)
	review("retention-expired", "reviewer", expired.SHA256, 200)
	work, path = claim("retention-expired"), operations+"/retention-expired"
	publish(25, protected)
	authorize(expired, 409)
	publish(26, expired)
	authorize(expired, 200)
	receipt(expired, "succeeded", "thin_snapshot_created", 409)
	receipt(expired, "succeeded", "thin_snapshot_retired", 200)
	cross := planFor("restore-thin-cross-pool", "f")
	publish(27, cross)
	submit("cross-pool", "viewer", cross, 403)
	submit("cross-pool", "admin", planFor("restore-thin-cross-pool", "e"), 409)
	submit("cross-pool", "admin", cross, 201)
	review("cross-pool", "admin", cross.SHA256, 403)
	review("cross-pool", "reviewer", cross.SHA256, 200)
	work, path = claim("cross-pool"), operations+"/cross-pool"
	if work.Operation.RunUntil == nil || time.Until(*work.Operation.RunUntil) < time.Hour {
		t.Fatalf("expected long-running operation budget, got %v", work.Operation.RunUntil)
	}
	renew := func(code int) {
		t.Helper()
		send("POST", path+"/renew", "agent", workspaceJSON(t, map[string]string{"lease": work.Lease, "sha256": cross.SHA256}), code, nil)
	}
	incomplete := cross
	incomplete.SHA256 = ""
	publish(28, incomplete)
	authorize(cross, 409)
	renew(409)
	publish(29, cross)
	authorize(cross, 200)
	publish(30, incomplete)
	renew(200)
	receipt(cross, "succeeded", "thin_snapshot_restored", 409)
	receipt(cross, "succeeded", "thin_cross_pool_restored", 200)
	acrossGroups := planFor("restore-thin-cross-pool", "a")
	publish(31, acrossGroups)
	submit("cross-vg", "admin", planFor("restore-thin-cross-pool", "b"), 409)
	submit("cross-vg", "admin", acrossGroups, 201)
	review("cross-vg", "reviewer", acrossGroups.SHA256, 200)
	work, path = claim("cross-vg"), operations+"/cross-vg"
	authorize(acrossGroups, 200)
	receipt(acrossGroups, "succeeded", "thin_cross_pool_restored", 200)
}
