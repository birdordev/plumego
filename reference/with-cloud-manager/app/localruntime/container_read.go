package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"with-cloud-manager/internal/identity"
)

func scanContainerSource(row interface{ Scan(...any) error }, extra ...any) (ContainerSource, error) {
	var value ContainerSource
	dest := []any{&value.Connector, &value.Engine, &value.Colima, &value.Runtime, &value.Namespace, &value.Observed, &value.Status, &value.Logs}
	err := row.Scan(append(dest, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrMissing
	}
	return value, err
}

func readContainerSnapshot(ctx context.Context, tx *sql.Tx, key containerScope) (ContainerSource, []MonitoredContainer, error) {
	var raw []byte
	source, err := scanContainerSource(tx.QueryRowContext(ctx, "SELECT "+containerSourceFields+",s.containers"+containerSourceJoin+
		" WHERE "+containerKey, key.args()...), &raw)
	if err != nil {
		return source, nil, err
	}
	var items []MonitoredContainer
	err = json.Unmarshal(raw, &items)
	return source, items, err
}

func (s Store) containerSources(ctx context.Context, token string, scope identity.Scope, connector, after string) (ContainerSourcePage, error) {
	const limit = 50
	result := ContainerSourcePage{Items: []ContainerSource{}}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		anchor, engine, _ := strings.Cut(after, "/")
		rows, err := tx.QueryContext(ctx, "SELECT "+containerSourceFields+containerSourceJoin+`
			WHERE (s.tenant_id,s.project_id)=($1,$2) AND ($3='' OR s.connector_id=$3)
			AND (s.connector_id,s.engine)>($4,$5) ORDER BY s.connector_id,s.engine LIMIT $6`,
			scope.Tenant, scope.Project, connector, anchor, engine, limit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(result.Items) == limit {
				last := result.Items[limit-1]
				result.Next = last.Connector + "/" + last.Engine
				break
			}
			source, err := scanContainerSource(rows)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, source)
		}
		return rows.Err()
	})
	return result, err
}

type containerQuery struct {
	project, state, name, after, uid string
}

func matchesContainerProject(item, selected string) bool {
	return selected == "" || selected == "_standalone" && item == "" || item == selected
}

func (s Store) monitoredContainers(ctx context.Context, token string, key containerScope, q containerQuery) (ContainerPage, error) {
	result := ContainerPage{Items: []MonitoredContainer{}, Projects: []string{}}
	err := s.read(ctx, token, key.Scope, func(tx *sql.Tx, _ identity.Scope) error {
		source, items, err := readContainerSnapshot(ctx, tx, key)
		if err != nil {
			return err
		}
		result.Source = source
		slices.SortFunc(items, func(a, b MonitoredContainer) int { return strings.Compare(a.ID, b.ID) })
		projects := map[string]bool{}
		for _, item := range items {
			projects[item.Project] = true
			if !matchesContainerProject(item.Project, q.project) {
				continue
			}
			result.addUsage(item)
			if item.ID <= q.after || q.uid != "" && item.ID != q.uid || !strings.Contains(strings.ToLower(item.Name), strings.ToLower(q.name)) ||
				q.state == "unhealthy" && !item.Unhealthy() || q.state == "running" && !item.Running() || q.state == "stopped" && item.Running() {
				continue
			}
			if len(result.Items) == 50 {
				result.Next = result.Items[49].ID
				continue
			}
			result.Items = append(result.Items, item)
		}
		for _, project := range slices.Sorted(maps.Keys(projects)) {
			if project == "" {
				project = "_standalone"
			}
			result.Projects = append(result.Projects, project)
		}
		return nil
	})
	return result, err
}

func (p *ContainerPage) addUsage(item MonitoredContainer) {
	p.Total++
	if item.Running() {
		p.Running++
	} else {
		p.Stopped++
	}
	if item.Unhealthy() {
		p.Unhealthy++
	}
	if p.Source.Status != "current" || item.Usage == nil {
		return
	}
	p.Measured++
	if p.Usage == nil {
		p.Usage = &ContainerSample{}
	}
	sample := item.Usage
	if sample.At.After(p.Usage.At) {
		p.Usage.At = sample.At
	}
	addSample(&p.Usage.CPU, sample.CPU)
	addSample(&p.Usage.Memory, sample.Memory)
	addSample(&p.Usage.RX, sample.RX)
	addSample(&p.Usage.TX, sample.TX)
}

func addSample(total **int64, sample *int64) {
	if sample == nil {
		return
	}
	if *total == nil {
		*total = new(int64)
	}
	**total += *sample
}

func (s Store) monitoredContainer(ctx context.Context, token string, key containerScope, uid string) (MonitoredContainer, error) {
	var result MonitoredContainer
	err := s.read(ctx, token, key.Scope, func(tx *sql.Tx, _ identity.Scope) error {
		_, items, err := readContainerSnapshot(ctx, tx, key)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.ID == uid {
				result = item
				return nil
			}
		}
		return ErrMissing
	})
	return result, err
}

func (s Store) containerSeries(ctx context.Context, token string, key containerScope, uid, project string, seconds int) (ContainerSeries, error) {
	result := ContainerSeries{Points: []ContainerSample{}, Step: max(60, ((seconds+14399)/14400)*60)}
	err := s.read(ctx, token, key.Scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, _, err := readContainerSnapshot(ctx, tx, key); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT date_bin(make_interval(secs=>$8),bucket,'2000-01-01 UTC'::timestamptz),
			avg(cpu)::bigint,avg(memory)::bigint,avg(rx)::bigint,avg(tx)::bigint
			FROM (SELECT s.bucket,sum(s.cpu_milli) cpu,sum(s.memory_bytes) memory,sum(s.rx_bytes) rx,sum(s.tx_bytes) tx
				FROM cmp_container_monitor_samples s WHERE `+containerKey+`
				AND ($5='' OR s.container_id=$5) AND ($6='' OR s.compose_project=CASE WHEN $6='_standalone' THEN '' ELSE $6 END)
				AND s.bucket>=statement_timestamp()-make_interval(secs=>$7) GROUP BY s.bucket) AS minutes
			GROUP BY 1 ORDER BY 1 LIMIT 241`, append(key.args(), uid, project, seconds, result.Step)...)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var point ContainerSample
			if err := rows.Scan(&point.At, &point.CPU, &point.Memory, &point.RX, &point.TX); err != nil {
				return err
			}
			result.Points = append(result.Points, point)
		}
		return rows.Err()
	})
	return result, err
}
