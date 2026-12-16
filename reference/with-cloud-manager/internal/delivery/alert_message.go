package delivery

import (
	"encoding/json"
	"time"
)

type alertDeliveryEvent struct {
	ID, Type, Tenant, Project, Rule string
	Revision                        int64
	SourceStatus                    string    `json:"source_status"`
	ResolutionReason                string    `json:"resolution_reason"`
	AlertID                         string    `json:"alert_id"`
	OccurredAt                      time.Time `json:"occurred_at"`
}

func readAlertDeliveryEvent(c claim) (alertDeliveryEvent, bool) {
	var event alertDeliveryEvent
	if len(c.body) > 64<<10 || json.Unmarshal(c.body, &event) != nil || !publicID.MatchString(event.ID) ||
		event.ID != c.id || event.Type != c.eventType || (event.Type != "project.alert.opened" && event.Type != "project.alert.resolved") ||
		event.Tenant != c.tenant || event.Project != c.project || !identifier.MatchString(event.Tenant) ||
		!identifier.MatchString(event.Project) || !identifier.MatchString(event.Rule) || !publicID.MatchString(event.AlertID) ||
		event.OccurredAt.IsZero() {
		return alertDeliveryEvent{}, false
	}
	return event, true
}

// 仅输出固定提示，避免将日志、路径或未经验证的运行时字段带入通知。
func (e alertDeliveryEvent) workloadDetail() string {
	var trigger, aligned string
	switch e.Rule {
	case "docker_container_unhealthy", "podman_container_unhealthy", "containerd_container_unhealthy":
		trigger = "Container unhealthy for at least two minutes. Check its state, events and logs."
		aligned = "The latest observation no longer reports this container as unhealthy. Check for replacement or removal."
	case "kubernetes_pod_unhealthy":
		trigger = "Pod unhealthy for at least two minutes. Check readiness, events and logs."
		aligned = "The latest observation no longer reports this Pod as unhealthy. Check for replacement or removal."
	case "container_source_unhealthy":
		switch e.SourceStatus {
		case "stale":
			trigger = "Container observations are overdue. Check the collector and its reporting schedule."
		case "unavailable":
			trigger = "Container collection failed. Check the runtime connection and collector permissions."
		}
		aligned = "Container observations have resumed."
	case "kubernetes_pod_source_stale":
		trigger = "Pod observations are overdue. Check the collector and its namespace access."
		aligned = "Pod observations have resumed."
	default:
		return ""
	}
	switch e.Type {
	case "project.alert.opened":
		if trigger != "" {
			return "Trigger: " + trigger
		}
	case "project.alert.resolved":
		switch e.ResolutionReason {
		case "aligned":
			return "Resolution: " + aligned
		case "monitoring_ended":
			return "Resolution: Monitoring ended. Recovery has not been verified."
		}
	}
	return ""
}
