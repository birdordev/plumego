package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"with-cloud-manager/internal/identity"
)

type ServiceRestartEvidence struct {
	WindowStart time.Time             `json:"window_start"`
	WindowEnd   time.Time             `json:"window_end"`
	Threshold   uint32                `json:"threshold"`
	Services    []ServiceRestartCount `json:"services"`
}

type ServiceRestartCount struct {
	Name       string `json:"name"`
	StartCount uint32 `json:"start_count"`
	EndCount   uint32 `json:"end_count"`
}

var restartEvidenceServiceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,119}\.service$`)
var errServiceRestartEvidence = errors.New("invalid service restart trigger evidence")

func (e ServiceRestartEvidence) valid() bool {
	span := e.WindowEnd.Sub(e.WindowStart)
	if e.WindowStart.IsZero() || span < 2*time.Minute || span > 15*time.Minute || span%time.Minute != 0 ||
		e.Threshold == 0 || len(e.Services) == 0 || len(e.Services) > 8 {
		return false
	}
	var previous string
	for _, service := range e.Services {
		if !restartEvidenceServiceName.MatchString(service.Name) || service.Name <= previous ||
			service.EndCount < service.StartCount || service.EndCount-service.StartCount < e.Threshold {
			return false
		}
		previous = service.Name
	}
	return true
}

func readAlertDetail(ctx context.Context, tx *sql.Tx, actor identity.Scope, alert *Alert) error {
	if alert.Rule != "linux_host_detail_threshold" || alert.SourceStatus != "service_restart_increase" {
		return readBudgetScope(ctx, tx, actor, alert)
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT service_restart_evidence FROM cmp_project_alerts
		WHERE (tenant_id,project_id,alert_id)=($1,$2,$3::uuid)`, actor.Tenant, actor.Project, alert.ID).Scan(&raw); err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}
	var evidence ServiceRestartEvidence
	if err := json.Unmarshal(raw, &evidence); err != nil || !evidence.valid() {
		return errors.Join(errServiceRestartEvidence, err)
	}
	evidence.WindowStart = evidence.WindowStart.UTC()
	evidence.WindowEnd = evidence.WindowEnd.UTC()
	alert.ServiceRestartEvidence = &evidence
	return nil
}
