package delivery

import (
	"strings"
	"testing"
)

func TestWorkloadAlertDetails(t *testing.T) {
	for _, tc := range []struct{ rule, status, trigger string }{
		{"docker_container_unhealthy", "unhealthy", "Container unhealthy"},
		{"containerd_container_unhealthy", "unhealthy", "Container unhealthy"},
		{"podman_container_unhealthy", "unhealthy", "Container unhealthy"},
		{"kubernetes_pod_unhealthy", "unhealthy", "Pod unhealthy"},
		{"container_source_unhealthy", "stale", "overdue"},
		{"container_source_unhealthy", "unavailable", "collection failed"},
		{"kubernetes_pod_source_stale", "stale", "overdue"},
	} {
		t.Run(tc.rule+"-"+tc.status, func(t *testing.T) {
			e := alertDeliveryEvent{Rule: tc.rule, Type: "project.alert.opened", SourceStatus: tc.status}
			if detail := e.workloadDetail(); !strings.Contains(detail, tc.trigger) {
				t.Fatal(detail)
			}
			e.Type = "project.alert.resolved"
			e.ResolutionReason = "aligned"
			if detail := e.workloadDetail(); !strings.HasPrefix(detail, "Resolution:") || strings.Contains(detail, "Trigger:") {
				t.Fatal(detail)
			}
			e.ResolutionReason = "monitoring_ended"
			if detail := e.workloadDetail(); !strings.Contains(detail, "Recovery has not been verified") {
				t.Fatal(detail)
			}
			e.ResolutionReason = "unexpected"
			if detail := e.workloadDetail(); detail != "" {
				t.Fatal(detail)
			}
		})
	}
}

func TestWorkloadChatRedaction(t *testing.T) {
	c := claim{id: "01020304-0102-0304-0102-030401020304", tenant: "tenant", project: "project", eventType: "project.alert.resolved"}
	c.body = []byte(`{"id":"01020304-0102-0304-0102-030401020304","alert_id":"11111111-2222-3333-4444-555555555555","tenant":"tenant","project":"project","type":"project.alert.resolved","rule":"podman_container_unhealthy","source_status":"private-status","subject_id":"private-subject","resolution_reason":"monitoring_ended","occurred_at":"2026-01-01T00:00:00Z"}`)
	message, ok := chatAlertMessage(c)
	if !ok || !strings.Contains(message, "Monitoring ended") || strings.Contains(message, "private-") {
		t.Fatal("unsafe or missing resolution detail")
	}
	c.project = "elsewhere"
	if _, ok := chatAlertMessage(c); ok {
		t.Fatal("cross-project claim accepted")
	}
}
