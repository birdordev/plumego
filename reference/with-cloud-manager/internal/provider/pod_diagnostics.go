package provider

import "time"

type PodEvent struct {
	UID     string    `json:"uid"`
	PodUID  string    `json:"pod_uid"`
	PodName string    `json:"pod_name"`
	Reason  string    `json:"reason"`
	Type    string    `json:"type"`
	Count   int32     `json:"count"`
	At      time.Time `json:"at"`
}

func (event PodEvent) Valid() bool {
	return ValidWorkloadUID(event.UID) && ValidWorkloadUID(event.PodUID) && ValidWorkloadName(event.PodName) &&
		podReason.MatchString(event.Reason) && (event.Type == "Normal" || event.Type == "Warning") && event.Count > 0 && !event.At.IsZero()
}

type DiagnosticLine struct {
	Time  time.Time `json:"at"`
	Level string    `json:"level"`
	Code  string    `json:"code"`
}

func (line DiagnosticLine) Valid() bool {
	if line.Time.IsZero() {
		return false
	}
	switch line.Level {
	case "debug", "info", "warn", "error", "unknown":
	default:
		return false
	}
	switch line.Code {
	case "startup", "shutdown", "timeout", "connection_refused", "out_of_memory", "panic", "health_check", "other":
		return true
	default:
		return false
	}
}
