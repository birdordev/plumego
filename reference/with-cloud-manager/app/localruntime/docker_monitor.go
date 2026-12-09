package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
)

type dockerMonitorFeed struct {
	source   dockerSource
	previous map[string]dockerMeasurement
}

func (a agent) pollDockerMonitor(ctx context.Context, feed *dockerMonitorFeed) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	source := feed.source
	report := ContainerReport{Identity: digest([]byte(source.EngineID)), Colima: source.ColimaProfile}
	sampling, cancel := context.WithTimeout(ctx, 16*time.Second)
	client, closeClient, sampleErr := localDockerClient(source.Socket)
	if sampleErr == nil {
		defer closeClient()
		var items []MonitoredContainer
		items, sampleErr = feed.observe(sampling, client, "http://docker")
		if sampleErr == nil {
			report.Containers = &items
			report.Logs = source.MonitorLogs
		}
	}
	cancel()
	report.At = time.Now().UTC().Truncate(time.Microsecond)
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	target := a.target.JoinPath("container-monitor", source.Name, "observation")
	err = projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodPut, Status: http.StatusOK, Body: raw},
		token, nil, io.Discard, a.transport)
	return errors.Join(err, sampleErr)
}

func dockerEngineMatches(ctx context.Context, client *http.Client, base, expected string) bool {
	var info struct{ ID string }
	return dockerGet(ctx, client, base, "/info", "", &info) == nil && info.ID == expected
}

func (f *dockerMonitorFeed) observe(ctx context.Context, client *http.Client, base string) ([]MonitoredContainer, error) {
	if !dockerEngineMatches(ctx, client, base, f.source.EngineID) {
		return nil, errObservation
	}
	var inventory []dockerContainer
	if err := dockerGet(ctx, client, base, "/containers/json", "all=1", &inventory); err != nil {
		return nil, err
	}
	ids := make([]string, 0)
	for _, item := range inventory {
		if !f.source.allowsContainer(item.Labels, item.Names) {
			continue
		}
		if !validSHA(item.ID) || len(ids) >= maxMonitoredContainers {
			return nil, errObservation
		}
		ids = append(ids, item.ID)
	}

	type observation struct {
		item  MonitoredContainer
		stats dockerMeasurement
		err   error
	}
	results := make([]observation, len(ids))
	var group sync.WaitGroup
	workers := min(len(ids), 4)
	for worker := range workers {
		group.Go(func() {
			for i := worker; i < len(ids); i += workers {
				item := &results[i]
				inspected, err := inspectMonitoredContainer(ctx, client, base, f.source, ids[i])
				if err != nil {
					item.err = err
					continue
				}
				item.item = inspected.container()
				if item.item.Running() && item.item.Started != nil {
					item.stats = collectContainerMeasurement(ctx, client, base, inspected, *item.item.Started)
					item.item.Usage = item.stats.sample(f.previous[item.item.ID])
				}
			}
		})
	}
	group.Wait()
	if !dockerEngineMatches(ctx, client, base, f.source.EngineID) {
		return nil, errObservation
	}
	items := make([]MonitoredContainer, 0, len(ids))
	next := make(map[string]dockerMeasurement, len(ids))
	for _, result := range results {
		if errors.Is(result.err, errDockerAbsent) {
			continue
		}
		if result.err != nil {
			return nil, result.err
		}
		if result.item.Usage != nil && !result.item.Usage.valid(*result.item.Started, time.Now()) {
			result.item.Usage = nil
		}
		if !result.item.valid(time.Now()) {
			return nil, errObservation
		}
		items = append(items, result.item)
		if !result.stats.Read.IsZero() {
			next[result.item.ID] = result.stats
		}
	}
	f.previous = next
	return items, nil
}

func (src dockerSource) allowsContainer(labels map[string]string, names []string) bool {
	if project := labels[projectLabel]; project != "" {
		return hasName(src.Projects, project)
	}
	for _, name := range names {
		if hasName(src.Containers, strings.TrimPrefix(name, "/")) {
			return true
		}
	}
	return false
}

type dockerInspect struct {
	ID, Name, Image string
	Created         time.Time
	RestartCount    int
	Config          struct {
		Labels map[string]string
		Tty    bool
	}
	HostConfig struct{ NetworkMode string }
	State      struct {
		Status    string
		OOMKilled bool
		ExitCode  int
		StartedAt time.Time
		Health    *struct{ Status string }
	}
}

func inspectMonitoredContainer(ctx context.Context, client *http.Client, base string, source dockerSource, uid string) (dockerInspect, error) {
	var item dockerInspect
	if !validSHA(uid) {
		return item, errObservation
	}
	err := dockerGet(ctx, client, base, "/containers/"+uid+"/json", "", &item)
	if err != nil {
		return item, err
	}
	if item.ID != uid || !source.allowsContainer(item.Config.Labels, []string{item.Name}) {
		return item, errDockerAbsent
	}
	return item, nil
}

func (item dockerInspect) container() MonitoredContainer {
	result := MonitoredContainer{ID: item.ID, Name: strings.TrimPrefix(item.Name, "/"),
		Project: item.Config.Labels[projectLabel], Created: item.Created, State: item.State.Status, Restarts: item.RestartCount,
		OOMKilled: item.State.OOMKilled, Health: "none"}
	if result.Project != "" {
		result.Service = item.Config.Labels[serviceLabel]
	}
	if digest, ok := strings.CutPrefix(item.Image, "sha256:"); ok && validSHA(digest) {
		result.ImageID = digest
	}
	if !item.State.StartedAt.IsZero() {
		result.Started = &item.State.StartedAt
	}
	if item.State.Health != nil {
		result.Health = item.State.Health.Status
	}
	if result.State == "exited" || result.State == "dead" {
		result.ExitCode = &item.State.ExitCode
	}
	return result
}
