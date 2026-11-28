package inventory

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type DesiredPowerSpec struct {
	State         string     `json:"state"`
	MaxAgeSeconds int        `json:"max_age_seconds"`
	Revision      int64      `json:"revision,string"`
	ModifiedAt    *time.Time `json:"modified_at,omitempty"`
}

type InstancePowerObservation struct {
	At           time.Time `json:"observed_at"`
	Provider     string    `json:"provider"`
	Status       string    `json:"provider_status"`
	Source       string    `json:"source"`
	State        string    `json:"state,omitempty"`
	Availability string    `json:"availability"`
}

type InstancePowerReport struct {
	OwnershipRevision int64                    `json:"ownership_revision,string"`
	Spec              DesiredPowerSpec         `json:"desired"`
	Observation       InstancePowerObservation `json:"observed"`
	Assessment        string                   `json:"assessment"`
}

type instancePowerRecord struct {
	spec        DesiredPowerSpec
	observation struct {
		InstancePowerObservation
		Removed, Missing bool
	}
	asOf                time.Time
	scopeID             int64
	ownershipRevision   int64
	boundRevision       int64
	ownershipSource     string
	boundSource         string
	accessible, current bool
}

func ReadInstancePowerReport(ctx context.Context, tx *sql.Tx, actor identity.Scope, target InstancePowerTarget) (InstancePowerReport, error) {
	record, err := readInstancePower(ctx, tx, actor, target)
	if err != nil {
		return InstancePowerReport{}, err
	}
	return record.report(), nil
}

func readInstancePower(ctx context.Context, tx *sql.Tx, actor identity.Scope, target InstancePowerTarget) (instancePowerRecord, error) {
	var record instancePowerRecord
	var owner string
	err := tx.QueryRowContext(ctx, `SELECT s.scope_id,a.provider,o.status,o.observed_at,o.power_observation_source,
		o.removed_at IS NOT NULL,o.missing_generation IS NOT NULL,
		a.mode IN ('read_only','write_enabled') AND (`+projectCanReadAccount+`),
		s.credential_revision=a.credential_revision AND o.seen_generation=s.generation,
		`+projectedOwner+`,`+projectedRevision+`,`+ownershipSource+`,
		COALESCE(d.state,'unset'),COALESCE(d.max_age_seconds,900),COALESCE(d.revision,0),d.modified_at,
		COALESCE(d.ownership_revision,0),COALESCE(d.ownership_source,''),statement_timestamp()
		FROM cmp_inventory_scopes AS s
		JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		JOIN cmp_inventory_objects AS o USING (scope_id)`+directInventoryOwnershipJoins+`
		LEFT JOIN cmp_instance_desired_power AS d
		    ON (d.tenant_id,d.project_id,d.scope_id,d.external_id)=($1,$2,o.scope_id,o.external_id)
		WHERE (s.tenant_id,s.account_id,s.region,s.kind,o.external_id)=($1,$3,$4,'instance',$5)`,
		actor.Tenant, actor.Project, target.Account, target.Region, target.ID).Scan(
		&record.scopeID, &record.observation.Provider, &record.observation.Status, &record.observation.At, &record.observation.Source,
		&record.observation.Removed, &record.observation.Missing, &record.accessible, &record.current,
		&owner, &record.ownershipRevision, &record.ownershipSource,
		&record.spec.State, &record.spec.MaxAgeSeconds, &record.spec.Revision, &record.spec.ModifiedAt,
		&record.boundRevision, &record.boundSource, &record.asOf)
	if errors.Is(err, sql.ErrNoRows) {
		return instancePowerRecord{}, identity.ErrForbidden
	}
	if err != nil {
		return instancePowerRecord{}, err
	}
	if owner != actor.Project || record.ownershipSource == "pending" || provider.InstanceStoppedState(record.observation.Provider) == "" {
		return instancePowerRecord{}, identity.ErrForbidden
	}
	return record, nil
}

func (r instancePowerRecord) hasCurrentSpec() bool {
	return r.ownershipRevision == r.boundRevision && r.ownershipSource == r.boundSource
}

func (r instancePowerRecord) report() InstancePowerReport {
	observation := r.observation.InstancePowerObservation
	observation.Availability = r.observationAvailability()
	if observation.Availability == "current" {
		observation.State = InstancePowerState(observation.Provider, observation.Status)
	}
	report := InstancePowerReport{OwnershipRevision: r.ownershipRevision, Spec: r.spec, Observation: observation}
	switch {
	case r.spec.State == "unset":
		report.Assessment = "unconfigured"
	case !r.hasCurrentSpec():
		report.Assessment = "scope_changed"
	case observation.Availability != "current":
		report.Assessment = observation.Availability
	case r.spec.ModifiedAt != nil && observation.At.Before(*r.spec.ModifiedAt):
		report.Assessment = "awaiting_observation"
	case observation.State == "":
		report.Assessment = "unknown_power"
	case observation.State == r.spec.State:
		report.Assessment = "aligned"
	default:
		report.Assessment = "drifted"
	}
	return report
}

func (r instancePowerRecord) observationAvailability() string {
	switch {
	case r.observation.Removed:
		return "removed"
	case !r.accessible:
		return "access_unavailable"
	case r.observation.Missing:
		return "missing_candidate"
	case !r.current || r.asOf.Sub(r.observation.At) > time.Duration(r.spec.MaxAgeSeconds)*time.Second:
		return "stale"
	default:
		return "current"
	}
}

func InstancePowerState(name, status string) string {
	if status == "" {
		return ""
	}
	if status == provider.InstanceStoppedState(name) {
		return "stopped"
	}
	if status == instanceRunningState(name) {
		return "running"
	}
	return ""
}

func instanceRunningState(name string) string {
	switch name {
	case provider.TencentCVM:
		return "RUNNING"
	case provider.AlibabaECS:
		return "Running"
	case provider.HuaweiECS:
		return "ACTIVE"
	default:
		return ""
	}
}
