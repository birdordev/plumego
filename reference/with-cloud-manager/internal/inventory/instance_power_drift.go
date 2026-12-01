package inventory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

type InstancePowerDrift struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Account       string    `json:"account"`
	Region        string    `json:"region"`
	Provider      string    `json:"provider"`
	DesiredState  string    `json:"desired_state"`
	ObservedState string    `json:"observed_state"`
	Source        string    `json:"source"`
	ObservedAt    time.Time `json:"observed_at"`
}

type InstancePowerDriftPage struct {
	Items []InstancePowerDrift `json:"items"`
	Next  string               `json:"next,omitempty"`
}

type driftPosition struct {
	filter string
	scope  int64
	id     string
}

func powerDriftPosition(q Query) (driftPosition, error) {
	if q.Limit < 1 || q.Limit > 200 || q.Kind != "" || q.Search != "" || len(q.Cursor) > 4096 {
		return driftPosition{}, ErrInvalidQuery
	}
	for _, value := range [...]string{q.Tenant, q.Project, q.Account, q.Region} {
		if len(value) > 256 || !validInventoryText(value) {
			return driftPosition{}, ErrInvalidQuery
		}
	}
	filter := sha256.Sum256([]byte(strings.Join([]string{q.Tenant, q.Project, q.Account, q.Region}, "\x00")))
	pos := driftPosition{filter: base64.RawURLEncoding.EncodeToString(filter[:])}
	if q.Cursor == "" {
		return pos, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(q.Cursor)
	if err != nil {
		return driftPosition{}, ErrInvalidQuery
	}
	fingerprint, tail, validFilter := strings.Cut(string(data), "/")
	scope, id, hasID := strings.Cut(tail, "/")
	pos.scope, err = strconv.ParseInt(scope, 10, 64)
	if !validFilter || fingerprint != pos.filter || !hasID || err != nil || pos.scope <= 0 ||
		id == "" || len(id) > provider.MaxObjectIDSize || !validInventoryText(id) {
		return driftPosition{}, ErrInvalidQuery
	}
	pos.id = id
	return pos, nil
}

func (s Store) ListInstancePowerDrift(ctx context.Context, token string, q Query) (InstancePowerDriftPage, error) {
	pos, err := powerDriftPosition(q)
	if err != nil {
		return InstancePowerDriftPage{}, err
	}
	result := InstancePowerDriftPage{Items: make([]InstancePowerDrift, 0, q.Limit)}
	err = s.readProject(ctx, token, q, func(tx *sql.Tx) error {
		return listInstancePowerDrift(ctx, tx, q, pos, &result)
	})
	if err != nil {
		return InstancePowerDriftPage{}, err
	}
	return result, nil
}

const instancePowerNative = `WITH native(provider,running,stopped) AS (
	VALUES ($3::text,$4::text,$5::text),($6,$7,$8),($9,$10,$11)
)`

const instancePowerJoins = `
	FROM cmp_instance_desired_power AS d
	JOIN cmp_inventory_scopes AS s ON (s.tenant_id,s.scope_id)=(d.tenant_id,d.scope_id)
	JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id)=(s.tenant_id,s.account_id)
	JOIN cmp_inventory_objects AS o ON (o.scope_id,o.external_id)=(d.scope_id,d.external_id)
	JOIN native ON native.provider=a.provider` + directInventoryOwnershipJoins

const trackedInstancePower = `(d.tenant_id,d.project_id)=($1,$2) AND s.kind='instance' AND d.state<>'unset'
		AND (` + projectCanReadAccount + `) AND (` + projectedOwner + `)=d.project_id
		AND (` + ownershipSource + `)<>'pending' AND o.removed_at IS NULL`

const comparablePowerObservation = `a.mode IN ('read_only','write_enabled')
		AND (` + projectedRevision + `,` + ownershipSource + `)=(d.ownership_revision,d.ownership_source)
		AND o.missing_generation IS NULL
		AND s.credential_revision=a.credential_revision AND o.seen_generation=s.generation
		AND o.observed_at>=d.modified_at
		AND o.observed_at>=statement_timestamp()-d.max_age_seconds*interval '1 second'`

const comparableObservedPower = `CASE
	WHEN ` + comparablePowerObservation + ` THEN CASE
		WHEN o.status=native.running THEN 'running'
		WHEN o.status=native.stopped THEN 'stopped'
	END
END `

const listInstancePowerDriftSQL = instancePowerNative + `
	SELECT d.scope_id,d.external_id,o.name,s.account_id,s.region,a.provider,d.state,
		observed.state,o.power_observation_source,o.observed_at` + instancePowerJoins + `
	CROSS JOIN LATERAL (SELECT ` + comparableObservedPower + ` AS state) AS observed
	WHERE ` + trackedInstancePower + `
		AND ($12='' OR s.account_id=$12) AND ($13='' OR s.region=$13)
		AND (d.scope_id,d.external_id)>($14,$15)
		AND observed.state<>d.state
	ORDER BY d.scope_id,d.external_id LIMIT $16`

func instancePowerArgs(tenant, project string) []any {
	args := make([]any, 0, 16)
	args = append(args, tenant, project)
	for _, name := range [...]string{provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS} {
		args = append(args, name, provider.InstanceRunningState(name), provider.InstanceStoppedState(name))
	}
	return args
}

func listInstancePowerDrift(ctx context.Context, tx *sql.Tx, q Query, pos driftPosition, result *InstancePowerDriftPage) (retErr error) {
	args := append(instancePowerArgs(q.Tenant, q.Project), q.Account, q.Region, pos.scope, pos.id, q.Limit+1)
	rows, err := tx.QueryContext(ctx, listInstancePowerDriftSQL, args...)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	var lastScope int64
	for rows.Next() {
		if len(result.Items) == q.Limit {
			id := result.Items[len(result.Items)-1].ID
			result.Next = base64.RawURLEncoding.EncodeToString([]byte(pos.filter + "/" + strconv.FormatInt(lastScope, 10) + "/" + id))
			break
		}
		var item InstancePowerDrift
		if err := rows.Scan(&lastScope, &item.ID, &item.Name, &item.Account, &item.Region, &item.Provider, &item.DesiredState,
			&item.ObservedState, &item.Source, &item.ObservedAt); err != nil {
			return err
		}
		result.Items = append(result.Items, item)
	}
	return rows.Err()
}
