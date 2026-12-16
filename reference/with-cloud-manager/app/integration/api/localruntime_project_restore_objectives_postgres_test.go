package apitest

import (
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceNativeProjectRestoreObjectives(t *testing.T) {
	for _, test := range []struct {
		name, limits, missed string
		met                  bool
	}{
		{"within limits", `{"max_rpo_ms":2000,"max_rto_ms":7}`, "", true},
		{"RPO missed", `{"max_rpo_ms":1999,"max_rto_ms":7}`, "missed_rpo", false},
		{"RTO missed", `{"max_rpo_ms":2000,"max_rto_ms":6}`, "missed_rto", false},
		{"both missed", `{"max_rpo_ms":1999,"max_rto_ms":6}`, "missed_both", false},
		{"legacy without objectives", "", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			checkNativeProjectRestoreObjectives(t, test.limits, test.missed, test.met)
		})
	}
}

func checkNativeProjectRestoreObjectives(t *testing.T, limits, missed string, met bool) {
	t.Helper()
	db := dbtest.Open(t)
	actors := seedRecoveryLedgerActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("PUT", editConnector+"/observation", "agent", registryPolicyObservation, 200, nil)

	const backupID = "00000000-0000-4000-8000-000000000089"
	const restoreID = "00000000-0000-4000-8000-000000000093"
	const prefix = editConnector + "/project-release"
	const op = editConnector + "/operations/" + restoreID
	hash := strings.Repeat("a", 64)
	desc := delivery.ProjectReleaseDescriptor{Name: "billing", Version: "v1", Generation: hash, Runtime: "go",
		HostSHA256: hash, ArtifactSHA256: hash, FragmentSHA256: hash, MemoryMiB: 64, CPUMilli: 300, ReadinessProbe: true}
	policy := delivery.ProjectDataBackupPolicy{RepositorySHA: hash, RegistrySHA: hash, RetiredSHA: hash}
	snapshot := delivery.ProjectDataBackupEvidence{ID: delivery.ProjectDataSnapshotID(backupID),
		ManifestSHA256: hash, PayloadSHA256: hash, Bytes: 4096}
	type nativeTarget struct {
		delivery.ProjectReleaseDescriptor
		Action  string                           `json:"action"`
		Policy  delivery.ProjectDataBackupPolicy `json:"data_backup"`
		Restore string                           `json:"restore_sha256,omitempty"`
	}
	backupTarget := nativeTarget{ProjectReleaseDescriptor: desc, Action: delivery.ProjectDataBackup, Policy: policy}
	backupIntent := delivery.ProjectDataBackupIntent(desc, policy, hash, snapshot.ID)
	backup := nativeRestoreObjectivePlan(backupTarget.Action, desc, backupIntent.BaselineSHA256, workspaceJSON(t, backupTarget),
		backupIntent.SHA256, `"data_backup":{"tree_sha256":"`+hash+`","snapshot":"`+snapshot.ID+`"}`)
	backupReceipt := localruntime.OperationReceipt{Status: "succeeded", State: "data_backed_up", SHA256: backup.SHA256, ProjectDataBackup: &snapshot}
	diagnosticExec(t, db, `INSERT INTO cmp_local_operations
		(tenant_id,project_id,connector_id,operation_id,plan,requester,approver,status,dispatch_at,receipt)
		VALUES ('tenant','project','site',$1,$2::jsonb,'admin','reviewer','succeeded',statement_timestamp(),$3::jsonb)`,
		backupID, workspaceJSON(t, backup), workspaceJSON(t, backupReceipt))

	target := nativeTarget{ProjectReleaseDescriptor: desc, Action: delivery.ProjectDataRestore, Policy: policy, Restore: hash}
	targetJSON := workspaceJSON(t, target)
	reference := time.Now().UTC().Add(-time.Second).Truncate(time.Millisecond)
	restore := delivery.ProjectDataRestorePlan{Project: desc.Name, HostSHA: hash, Policy: policy, DestinationSHA: hash,
		Snapshot: snapshot, SnapshotAt: reference.Add(-2 * time.Second), ReferenceAt: reference, Bundle: delivery.ProjectDataRestoreBundle(restoreID)}
	restore.SHA256 = composeFixtureDigest(workspaceJSON(t, restore))
	source := `{"operation":"` + backupID + `","snapshot":` + workspaceJSON(t, snapshot) + `}`
	manifest := `"data_restore":{"source":` + source + `,"plan":` + workspaceJSON(t, restore)
	input := `"data_restore":{"source":` + source + `,"reference_at":` + workspaceJSON(t, reference)
	if limits != "" {
		manifest += `,"objectives":` + limits
		input += `,"objectives":` + limits
	}
	plan := nativeRestoreObjectivePlan(target.Action, desc, restore.SHA256, targetJSON, restore.SHA256, manifest+"}")
	key := composeFixtureDigest("native-project\x00" + desc.Name + "\x00" + desc.Version + "\x00" + target.Action)
	targets := `{"` + key + `":` + targetJSON + `}`
	request := `{"id":"` + restoreID + `","profile":"` + key + `","generation":"` + hash + `",` + input + "}}"
	send("POST", prefix+"-preflight-claim", "agent", targets, 200, nil)
	if limits != "" {
		send("POST", prefix+"-preflights", "admin", strings.Replace(request, limits, `{"max_rto_ms":7}`, 1), 400, nil)
	}
	send("POST", prefix+"-preflights", "admin", request, 201, nil)
	var preflight struct{ Lease string }
	send("POST", prefix+"-preflight-claim", "agent", targets, 200, &preflight)
	preview := map[string]any{"lease": preflight.Lease, "status": "ready", "plan": plan}
	if limits != "" {
		wrongLimits := nativeRestoreObjectivePlan(target.Action, desc, restore.SHA256, targetJSON, restore.SHA256,
			strings.Replace(manifest, limits, `{"max_rpo_ms":0,"max_rto_ms":1}`, 1)+"}")
		preview["plan"] = wrongLimits
		send("PUT", prefix+"-preflights/"+restoreID+"/receipt", "agent", workspaceJSON(t, preview), 409, nil)
		preview["plan"] = plan
	}
	send("PUT", prefix+"-preflights/"+restoreID+"/receipt", "agent", workspaceJSON(t, preview), 200, nil)
	send("POST", prefix+"-preflights/"+restoreID+"/submit", "admin", workspaceJSON(t, map[string]string{"sha256": plan.SHA256}), 201, nil)
	send("PUT", op+"/review", "reviewer", workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}), 200, nil)
	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", "", 200, &work)
	evaluate := func() {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project' THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
		controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
		if worked, err := controller.EvaluateNext(t.Context()); err != nil || !worked {
			t.Fatalf("项目告警评估失败 %v %v", worked, err)
		}
	}
	checkWait := func(shouldWait bool) {
		t.Helper()
		var page recoveryLedgerTestPage
		send("GET", recoveryLedgerPath+"?kind=site-project-data-restore&target=billing&outcome=overdue", "viewer", "", 200, &page)
		if (len(page.Items) > 0) != shouldWait || (shouldWait && (len(page.Items) != 1 || page.Items[0].ID != restoreID)) {
			t.Fatalf("等待筛选结果不符 %+v", page)
		}
	}
	checkWait(false)
	send("POST", op+"/authorize", "agent", workspaceJSON(t, map[string]string{"lease": work.Lease, "sha256": plan.SHA256}), 200, nil)

	// 最大预算为 7 毫秒，以数据库时钟确认已跨过等待期限。
	diagnosticExec(t, db, `SELECT pg_sleep(0.010)`)
	checkWait(limits != "")
	evaluate()
	var waiting localruntime.NativeProjectDetail
	send("GET", editConnector+"/native-projects/billing", "viewer", "", 200, &waiting)
	pending := waiting.Protection.Restore
	waitBudget := 7 * time.Millisecond
	if missed == "missed_both" || missed == "missed_rto" {
		waitBudget = 6 * time.Millisecond
	}
	if pending == nil || pending.WriteAuthorizedAt.IsZero() || pending.Measurement != nil || !pending.RTODeadlineAt.IsZero() ||
		(waiting.Protection.OverdueAlertID != nil) != (limits != "") || waiting.Protection.AlertID != nil ||
		(limits != "" && (!pending.WaitDeadlineAt.Equal(pending.WriteAuthorizedAt.Add(waitBudget)) || !pending.OverdueAsOf.After(pending.WaitDeadlineAt))) {
		t.Fatalf("授权等待未正确展示 %+v", pending)
	}
	start := time.Now().UTC().Add(-7 * time.Millisecond)
	proof := delivery.ProjectDataRestoreEvidence{OperationID: restoreID, PlanSHA: plan.SHA256,
		Bundle: restore.Bundle, TreeSHA: hash, StartedAt: start, ReadBackAt: start.Add(7 * time.Millisecond),
		ObservedRPOMS: 2000, ObservedRTOMS: 7}
	status, state := "succeeded", "data_restored"
	if !met {
		status, state = "rejected", "recovery_objectives_missed"
	}
	wrongStatus, wrongState := "rejected", "recovery_objectives_missed"
	if !met {
		wrongStatus, wrongState = "succeeded", "data_restored"
	}
	receipt := map[string]any{"lease": work.Lease, "sha256": plan.SHA256,
		"status": wrongStatus, "state": wrongState, "project_data_restore": proof}
	send("PUT", op+"/receipt", "agent", workspaceJSON(t, receipt), 409, nil)
	receipt["status"], receipt["state"] = status, state
	delete(receipt, "project_data_restore")
	send("PUT", op+"/receipt", "agent", workspaceJSON(t, receipt), 409, nil)
	receipt["project_data_restore"] = proof
	send("PUT", op+"/receipt", "agent", workspaceJSON(t, receipt), 200, nil)
	send("PUT", op+"/receipt", "agent", workspaceJSON(t, receipt), 200, nil)
	get := func(path string, out any) { send("GET", path, "viewer", "", 200, out) }
	if limits != "" {
		assertRecoveryLedgerMeasurement(t, get, "site-project-data-restore", restoreID, status, 2000, 7, proof.ReadBackAt, met)
	} else {
		var page recoveryLedgerTestPage
		get(recoveryLedgerPath+"?kind=site-project-data-restore", &page)
		if len(page.Items) != 1 || page.Items[0].Budget != nil || page.Items[0].Measurement == nil {
			t.Fatalf("legacy restore lost its evidence: %+v", page)
		}
	}
	expected := "unbudgeted"
	if limits != "" {
		expected = "missed"
		if met {
			expected = "met"
		}
	}
	var filtered recoveryLedgerTestPage
	get(recoveryLedgerPath+"?kind=site-project-data-restore&outcome="+expected, &filtered)
	if len(filtered.Items) != 1 || filtered.Items[0].ID != restoreID {
		t.Fatalf("isolated restore did not match outcome %s: %+v", expected, filtered)
	}
	for _, filter := range []string{"missed_rpo", "missed_rto", "missed_both"} {
		var matches recoveryLedgerTestPage
		get(recoveryLedgerPath+"?target=billing&outcome="+filter, &matches)
		if filter == missed && (len(matches.Items) != 1 || matches.Items[0].ID != restoreID) || filter != missed && len(matches.Items) > 0 {
			t.Fatalf("超限筛选 %s 与预期 %s 不一致 %+v", filter, missed, matches)
		}
	}
	evaluate()
	checkWait(false)
	for _, suffix := range []string{"", "?before=" + backupID} {
		var detail localruntime.NativeProjectDetail
		get(editConnector+"/native-projects/billing"+suffix, &detail)
		p := detail.Protection
		if p.Connector != "site" || p.Backup == nil || p.Backup.ID != backupID || p.Backup.Status != "succeeded" ||
			p.Restore == nil || p.Restore.ID != restoreID || p.Restore.Status != status || p.Restore.Measurement == nil ||
			p.OverdueAlertID != nil || !p.Restore.WaitDeadlineAt.IsZero() || (p.AlertID != nil) != (missed != "") || (suffix != "" && len(detail.Releases.Items) != 0) {
			t.Fatalf("项目数据保护摘要不匹配 %s %+v", suffix, p)
		}
	}
	timeline := filtered.Items[0].Timeline
	if timeline == nil || !timeline.RecoveryPointAt.Equal(restore.SnapshotAt) || !timeline.ReferenceAt.Equal(reference) ||
		!timeline.StartedAt.Equal(proof.StartedAt) || !timeline.FailureAt.IsZero() {
		t.Fatalf("unexpected isolated restore timeline: %+v", timeline)
	}
}

func nativeRestoreObjectivePlan(action string, desc delivery.ProjectReleaseDescriptor, baseline, target, intent, entry string) localruntime.OperationPlan {
	plan := localruntime.OperationPlan{Kind: "site-project-release", Target: desc.Name, Version: desc.Version, Action: action,
		ArtifactSHA256: desc.ArtifactSHA256, BaselineSHA256: baseline,
		Manifest: `{"target":` + target + `,"intent_sha256":"` + intent + `","previous_state":"retired",` + entry + "}"}
	plan.SHA256 = composeFixtureDigest(strings.Join([]string{"native-project-console-v1", plan.Target,
		plan.Version, plan.Action, plan.ArtifactSHA256, plan.BaselineSHA256, plan.Manifest}, "\x00"))
	return plan
}
