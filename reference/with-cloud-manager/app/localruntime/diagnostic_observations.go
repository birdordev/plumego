package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"with-cloud-manager/internal/identity"
)

const DiagnosticTimelineMigration = "0423_local_diagnostic_timeline"
const connectorHeartbeatTimeout = 90 * time.Second

type observedDiagnostic struct {
	At      time.Time `json:"at"`
	Source  string    `json:"source"`
	Subject string    `json:"subject"`
	Context string    `json:"context"`
	Code    string    `json:"code"`
	State   string    `json:"state"`
}

func heartbeatDiagnostics(connector string, previous *time.Time, at time.Time) []observedDiagnostic {
	if previous == nil {
		return []observedDiagnostic{{At: at, Source: "connector", Subject: connector, Code: "connected", State: "online"}}
	}
	if offline, ok := connectorOfflineDiagnostic(connector, previous, at); ok {
		return []observedDiagnostic{offline, {At: at, Source: "connector", Subject: connector, Code: "recovered", State: "online"}}
	}
	return nil
}

func connectorOfflineDiagnostic(connector string, previous *time.Time, at time.Time) (observedDiagnostic, bool) {
	if previous == nil || !at.After(previous.Add(connectorHeartbeatTimeout)) {
		return observedDiagnostic{}, false
	}
	return observedDiagnostic{At: previous.Add(connectorHeartbeatTimeout), Source: "connector", Subject: connector, Code: "offline", State: "offline"}, true
}

func resourceDiagnostics(previous, current []Resource, at time.Time) []observedDiagnostic {
	before := make(map[string]Resource, len(previous))
	for _, resource := range previous {
		before[resource.ID] = resource
	}
	var events []observedDiagnostic
	for _, resource := range current {
		old := before[resource.ID]
		delete(before, resource.ID)
		if resource.Kind != old.Kind {
			old = Resource{}
		}
		switch {
		case resource.Kind == mysqlArchiveKind || resource.Kind == postgresWALKind:
			if event, changed := archiveDiagnostic(old, resource, at); changed {
				events = append(events, event)
			}
		case resource.Kind == protectionScheduleKind && resource.Protection != nil:
			events = append(events, protectionDiagnostics(resource.Name, old.Protection, resource.Protection, at)...)
		case resource.Kind == "linux-host":
			var services map[string]string
			if old.Host != nil {
				services = old.Host.Services
			}
			var currentServices map[string]string
			if resource.Host != nil {
				currentServices = resource.Host.Services
			}
			for service, state := range currentServices {
				if services[service] != state {
					code := "service_state_changed"
					if services[service] == "" {
						code = "service_observed"
					}
					events = append(events, observedDiagnostic{at, "host", resource.ID, service, code, state})
				}
			}
			for service := range services {
				if _, present := currentServices[service]; !present {
					events = append(events, observedDiagnostic{at, "host", resource.ID, service, "service_unobserved", ""})
				}
			}
		case resource.Fleet != nil && old.Fleet != nil:
			events = append(events, fleetDiagnostics(resource.ID, old.Fleet, resource.Fleet, at)...)
		}
	}
	for _, old := range before {
		switch old.Kind {
		case mysqlArchiveKind, postgresWALKind:
			events = append(events, observedDiagnostic{at, "archive", old.Name, old.Kind, "archive_removed", ""})
		case protectionScheduleKind:
			events = append(events, observedDiagnostic{at, "protection", old.Name, "", "schedule_removed", ""})
		}
	}
	return events
}

func fleetDiagnostics(id string, old, next *FleetSample, at time.Time) []observedDiagnostic {
	if old.SystemUUID != next.SystemUUID || changedKnownValue(old.NodeUID, next.NodeUID) || changedKnownValue(old.PlanSHA256, next.PlanSHA256) {
		return []observedDiagnostic{{at, "fleet", id, "", "fleet_identity_changed", ""}}
	}
	var events []observedDiagnostic
	for _, change := range []struct{ layer, old, current string }{
		{"power", old.Power, next.Power}, {"hardware", old.Hardware, next.Hardware},
		{"host", old.Host, next.Host}, {"service", old.Service, next.Service}, {"node", old.Node, next.Node},
		{"api", diagnosticReadiness(old.APIReady), diagnosticReadiness(next.APIReady)},
		{"etcd", diagnosticReadiness(old.Etcd), diagnosticReadiness(next.Etcd)},
	} {
		if change.old != change.current {
			events = append(events, observedDiagnostic{at, "fleet", id, change.layer, "fleet_state_changed", change.current})
		}
	}
	return events
}

func changedKnownValue(old, current string) bool { return old != "" && current != "" && old != current }

func diagnosticReadiness(value *bool) string {
	switch {
	case value == nil:
		return "unknown"
	case *value:
		return "ready"
	default:
		return "not_ready"
	}
}

func appendDiagnosticObservations(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, events []observedDiagnostic) error {
	if len(events) == 0 {
		return nil
	}
	body, err := json.Marshal(events)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_local_diagnostic_events
		(tenant_id,project_id,connector_id,at,source,subject,context,code,state)
		SELECT $1,$2,$3,e.at,e.source,e.subject,e.context,e.code,e.state
		FROM jsonb_to_recordset($4::jsonb) AS e(at timestamptz,source text,subject text,context text,code text,state text)
		ON CONFLICT DO NOTHING`, scope.Tenant, scope.Project, connector, body)
	return err
}

func PruneDiagnosticObservations(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_diagnostic_events
		WHERE (tenant_id,project_id)=($1,$2) AND at<statement_timestamp()-interval '7 days'`, tenant, project)
	return err
}
