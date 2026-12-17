package apitest

import (
	"context"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	dispatch "with-cloud-manager/internal/delivery"
)

const protectionAlertRule = "local_protection_schedule_unhealthy"

func TestAcceptanceLocalProtectionScheduleAlerts(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"other","agent":"agent2"}`, 201, nil)
	send("PUT", "/v1/tenants/tenant/projects/project/alert-notification-groups/backups", "admin",
		workspaceJSON(t, map[string]any{"after": 0, "enabled": true, "rules": []string{protectionAlertRule, repositoryRule}}), 200, nil)
	hook, reject, events, secret := failedAlertWebhook(t)
	reject.Store(false)
	sink, err := dispatch.NewDestination(dispatch.Config{ID: "backup-test", Tenant: "tenant", Project: "project",
		Endpoint: hook.URL, Secret: secret, IncludeAlerts: true, AlertGroup: "backups"})
	if err != nil {
		t.Fatal(err)
	}
	store := dispatch.NewStore(db)
	if err := store.Register(ctx, sink); err != nil {
		t.Fatal(err)
	}
	mail, rejectMail, messages := failedAlertSMTP(t)
	rejectMail.Store(false)
	mailSink, err := dispatch.NewDestination(dispatch.Config{ID: "backup-mail", Tenant: "tenant", Project: "project",
		SMTP: &mail, IncludeAlerts: true, AlertGroup: "backups"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Register(ctx, mailSink); err != nil {
		t.Fatal(err)
	}
	publisher, err := dispatch.NewPublisher(ctx, store, []dispatch.Destination{sink, mailSink}, hook.Client())
	if err != nil {
		t.Fatal(err)
	}
	publishing, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(publishing, dispatch.PublisherLive) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	sequence := int64(0)
	report := func(resources *[]localruntime.Resource) {
		t.Helper()
		sequence++
		send("PUT", diagnosticsSite+"/observation", "agent",
			workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: resources}), 200, nil)
	}
	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	subject := "site/nightly"
	evaluate := func(count int, status, trigger, resolution string) {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project'
			THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
		if worked, err := controller.EvaluateNext(ctx); err != nil || !worked {
			t.Fatalf("backup evaluation worked=%t err=%v", worked, err)
		}
		var page alerts.Page
		send("GET", "/v1/tenants/tenant/projects/project/alerts?rule="+protectionAlertRule+"&status=all", "viewer", "", 200, &page)
		if len(page.Items) != count {
			t.Fatalf("unexpected backup alerts: %+v", page.Items)
		}
		if count > 0 {
			a := page.Items[0]
			if a.Status != status || a.SourceStatus != trigger || a.ResolutionReason != resolution || a.SubjectID != subject {
				t.Fatalf("unexpected backup alert: %+v", a)
			}
		}
	}
	report(protectionAlertResources("waiting", nil))
	evaluate(0, "", "", "")

	now := time.Now().UTC().Truncate(time.Second)
	slot := now.Add(-2 * time.Hour)
	captureFailed := protectionAlertReceipt(slot, now.Add(-30*time.Minute), slot.Add(24*time.Hour), "capture_failed")
	report(protectionAlertResources("capture_failed", &captureFailed))
	evaluate(1, "open", "capture_failed", "")
	evaluate(1, "open", "capture_failed", "")

	remoteFailed := protectionAlertReceipt(slot, now.Add(-15*time.Minute), slot.Add(24*time.Hour), "remote_failed")
	report(protectionAlertResources("remote_failed", &remoteFailed))
	evaluate(1, "open", "capture_failed", "")
	replayed := protectionAlertReceipt(slot, now.Add(-20*time.Minute), slot.Add(24*time.Hour), "complete")
	report(protectionAlertResources("complete", &replayed))
	evaluate(1, "open", "capture_failed", "")

	fresh := protectionAlertReceipt(slot, now.Add(-time.Minute), slot.Add(24*time.Hour), "complete")
	report(protectionAlertResources("complete", &fresh))
	diagnosticExec(t, db, `UPDATE cmp_local_connectors SET observed_at=statement_timestamp()-interval '2 minutes',
		last_seen_at=statement_timestamp()-interval '2 minutes' WHERE connector_id='site'`)
	evaluate(1, "open", "capture_failed", "")
	report(nil)
	evaluate(1, "open", "capture_failed", "")
	fresh.Current.RemoteVerification = delivery.RemoteManifestVerified
	fresh.LastSuccess.RemoteVerification = delivery.RemoteManifestVerified
	report(protectionAlertResources("complete", &fresh))
	evaluate(1, "open", "capture_failed", "")
	fresh.Current.RemoteVerification = delivery.RemotePayloadVerified
	fresh.LastSuccess.RemoteVerification = delivery.RemotePayloadVerified
	report(protectionAlertResources("complete", &fresh))
	evaluate(1, "resolved", "capture_failed", "aligned")

	missedSlot := now.Add(-time.Hour)
	oldSlot := missedSlot.Add(-24 * time.Hour)
	overdue := protectionAlertReceipt(oldSlot, oldSlot.Add(time.Minute), missedSlot, "complete")
	report(protectionAlertResources("complete", &overdue))
	evaluate(2, "open", "overdue", "")
	newSlot := now.Add(-30 * time.Minute)
	fresh = protectionAlertReceipt(newSlot, now.Add(-time.Minute), newSlot.Add(24*time.Hour), "complete")
	fresh.Current.RemoteVerification = delivery.RemoteManifestVerified
	fresh.LastSuccess.RemoteVerification = delivery.RemoteManifestVerified
	report(protectionAlertResources("complete", &fresh))
	evaluate(2, "resolved", "overdue", "aligned")

	report(protectionAlertResources("remote_failed", &remoteFailed))
	evaluate(2, "resolved", "overdue", "aligned")
	currentFailure := protectionAlertReceipt(newSlot, now.Add(-30*time.Second), newSlot.Add(24*time.Hour), "remote_failed")
	lastVerified := protectionAlertReceipt(newSlot, now.Add(-time.Minute), newSlot.Add(24*time.Hour), "complete")
	lastVerified.LastSuccess.RemoteVerification = delivery.RemotePayloadVerified
	currentFailure.LastSuccess = lastVerified.LastSuccess
	report(protectionAlertResources("remote_failed", &currentFailure))
	evaluate(3, "open", "remote_failed", "")
	var snapshot localruntime.Snapshot
	send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
	if len(snapshot.Resources) != 1 || snapshot.Resources[0].Protection == nil || snapshot.Resources[0].Protection.Receipt == nil {
		t.Fatalf("missing protection evidence: %+v", snapshot.Resources)
	}
	got := snapshot.Resources[0].Protection.Receipt
	if got.Current.RemoteVerification != "" || got.LastSuccess == nil || got.LastSuccess.RemoteVerification != delivery.RemotePayloadVerified {
		t.Fatalf("backup readback scope was not preserved: %+v", got)
	}
	report(&[]localruntime.Resource{})
	evaluate(3, "resolved", "remote_failed", "monitoring_ended")

	firstSlot := now.Add(-20 * time.Minute)
	first := func(receipt *delivery.ProtectionStatus) *[]localruntime.Resource {
		status, state := "waiting", "unknown"
		if receipt != nil {
			status, state = receipt.Current.State, "degraded"
			if status == "complete" {
				state = "running"
			}
		}
		return &[]localruntime.Resource{{ID: "protection-schedule/first", Kind: "protection-schedule", Name: "first", State: state,
			Protection: &localruntime.ProtectionObservation{Status: status, Receipt: receipt,
				ActiveAt: firstSlot, ExpectedSlot: firstSlot, NextDue: firstSlot.Add(24 * time.Hour)}}}
	}
	oldFailure := protectionAlertReceipt(firstSlot.Add(-time.Minute), now.Add(-time.Minute), firstSlot.Add(24*time.Hour), "capture_failed")
	oldFailure.Schedule = "first"
	beforeActivation := first(&oldFailure)
	(*beforeActivation)[0].Protection.ActiveAt = now.Add(time.Minute)
	(*beforeActivation)[0].Protection.ExpectedSlot = time.Time{}
	report(beforeActivation)
	evaluate(3, "resolved", "remote_failed", "monitoring_ended")
	subject = "site/first"
	report(first(nil))
	evaluate(4, "open", "overdue", "")
	beforeFirst := protectionAlertReceipt(firstSlot.Add(-time.Minute), now.Add(-time.Minute), firstSlot.Add(23*time.Hour), "complete")
	beforeFirst.Schedule = "first"
	beforeFirst.Current.BackupID = "first-" + beforeFirst.Current.Slot.Format("20060102")
	beforeFirst.LastSuccess = &beforeFirst.Current
	report(first(&beforeFirst))
	evaluate(4, "open", "overdue", "")
	firstSuccess := protectionAlertReceipt(firstSlot, now.Add(-time.Second), firstSlot.Add(24*time.Hour), "complete")
	firstSuccess.Schedule = "first"
	firstSuccess.Current.BackupID = "first-" + firstSlot.Format("20060102")
	firstSuccess.LastSuccess = &firstSuccess.Current
	report(first(&firstSuccess))
	evaluate(4, "resolved", "overdue", "aligned")
	awaitNotifications := func(total, unread int, quota, trigger string) {
		t.Helper()
		waitDeliveryRows(t, db, "delivered_at", "project.alert.opened", total*2, "backup-test", "backup-mail")
		waitDeliveryRows(t, db, "delivered_at", "project.alert.resolved", total*2, "backup-test", "backup-mail")
		for i := range unread {
			select {
			case event := <-events:
				if quota != "" && (event.SourceStatus != quota || event.EventType != []string{"project.alert.opened", "project.alert.resolved"}[i]) {
					t.Fatalf("签名通知中的配额原因或事件顺序不符：%+v", event)
				}
			case <-time.After(time.Second):
				t.Fatal("signed alert did not arrive")
			}
			select {
			case message := <-messages:
				if trigger == "" && strings.Contains(message, "Trigger:") || trigger != "" && !strings.Contains(message, "Trigger: "+trigger) {
					t.Fatal("备份告警邮件的配额提示不符")
				}
			case <-time.After(time.Second):
				t.Fatal("未收到备份通知邮件")
			}
		}
	}
	awaitNotifications(4, 8, "", "")

	interrupted := currentFailure
	interrupted.Current = delivery.ProtectionAttempt{Slot: newSlot, StartedAt: now.Add(-10 * time.Second), State: "running"}
	running := protectionAlertResources("running", &interrupted)
	(*running)[0].State = "running"
	report(running)
	evaluate(4, "resolved", "overdue", "aligned")
	subject = "site/nightly"
	report(protectionAlertResources("interrupted", &interrupted))
	evaluate(5, "open", "interrupted", "")
	evaluate(5, "open", "interrupted", "")
	lastVerified.Current.RemoteVerification = delivery.RemotePayloadVerified
	report(protectionAlertResources("complete", &lastVerified))
	evaluate(5, "open", "interrupted", "")
	recovered := protectionAlertReceipt(newSlot, now.Add(-time.Second), newSlot.Add(24*time.Hour), "complete")
	recovered.Current.StartedAt = now.Add(-5 * time.Second)
	recovered.LastSuccess = &recovered.Current
	report(protectionAlertResources("complete", &recovered))
	evaluate(5, "open", "interrupted", "")
	recovered.Current.RemoteVerification = delivery.RemoteManifestVerified
	report(protectionAlertResources("complete", &recovered))
	evaluate(5, "open", "interrupted", "")
	recovered.Current.RemoteVerification = delivery.RemotePayloadVerified
	report(protectionAlertResources("complete", &recovered))
	evaluate(5, "resolved", "interrupted", "aligned")

	var timeline localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=alert&protection_schedule=nightly", "viewer", "", 200, &timeline)
	var matches int
	for _, item := range timeline.Items {
		if item.Subject == "site/nightly" {
			matches++
		}
	}
	if matches != 8 {
		t.Fatalf("backup alert transitions missing from timeline: %+v", timeline.Items)
	}
	send("GET", diagnosticsConnectorList+"/other/diagnostics?source=alert", "viewer", "", 200, &timeline)
	if len(timeline.Items) != 0 {
		t.Fatalf("backup alerts escaped their connector: %+v", timeline.Items)
	}
	awaitNotifications(5, 2, "", "")

	for i, tc := range []struct{ code, trigger string }{
		{"snapshot_count", "Snapshot count limit reached"},
		{"snapshot_bytes", "Snapshot byte limit exceeded"},
	} {
		start := now.Add(time.Duration(-20+i*5) * time.Minute)
		name := []string{"count", "bytes"}[i]
		subject = "site/" + name
		quotaReport := func(receipt delivery.ProtectionStatus) {
			t.Helper()
			receipt.Schedule = name
			items := protectionAlertResources(receipt.Current.State, &receipt)
			(*items)[0].Name = name
			(*items)[0].ID = "protection-schedule/" + name
			report(items)
		}
		failed := protectionAlertReceipt(start, start.Add(time.Minute), start.Add(24*time.Hour), "capture_failed")
		failed.Current.QuotaLimit = tc.code
		quotaReport(failed)
		evaluate(6+i, "open", tc.code, "")
		evaluate(6+i, "open", tc.code, "")
		complete := protectionAlertReceipt(start, start.Add(2*time.Minute), start.Add(24*time.Hour), "complete")
		complete.Current.BackupID = name + "-" + start.Format("20060102")
		complete.Current.RemoteVerification = delivery.RemotePayloadVerified
		complete.LastSuccess = &complete.Current
		quotaReport(complete)
		evaluate(6+i, "resolved", tc.code, "aligned")
		awaitNotifications(6+i, 2, tc.code, tc.trigger)
	}
	audit := &delivery.ProtectionAudit{Schedule: "nightly", CheckedAt: now.Add(-time.Minute), State: "complete", Usage: &delivery.ProtectionAuditUsage{Retention: true, Unresolved: 1}}
	items := protectionAlertResources("waiting", nil)
	(*items)[0].Protection.Audit = audit
	report(items)
	evaluate(7, "resolved", "snapshot_bytes", "aligned")
	evaluate(7, "resolved", "snapshot_bytes", "aligned")
	audit.CheckedAt = now
	audit.Usage.Unresolved = 0
	report(items)
	evaluate(7, "resolved", "snapshot_bytes", "aligned")
	awaitNotifications(8, 2, "protection_blocked", "Repository protection unverified")
}

func protectionAlertReceipt(slot, finished, next time.Time, state string) delivery.ProtectionStatus {
	attempt := delivery.ProtectionAttempt{Slot: slot, StartedAt: slot, FinishedAt: &finished, State: state}
	if state != "capture_failed" {
		attempt.BackupID = "nightly-" + slot.Format("20060102")
	}
	report := delivery.ProtectionStatus{Version: 1, Schedule: "nightly", Source: "website-files", RemoteRequired: true,
		NextDue: next, Current: attempt}
	if state == "complete" {
		report.Current.RemoteSHA256 = strings.Repeat("a", 64)
		last := report.Current
		report.LastSuccess = &last
	}
	return report
}

func protectionAlertResources(status string, receipt *delivery.ProtectionStatus) *[]localruntime.Resource {
	state := "degraded"
	if status == "waiting" {
		state = "unknown"
	}
	if status == "complete" {
		state = "running"
	}
	return &[]localruntime.Resource{{ID: "protection-schedule/nightly", Kind: "protection-schedule", Name: "nightly",
		State: state, Protection: &localruntime.ProtectionObservation{Status: status, Receipt: receipt}}}
}
