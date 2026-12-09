package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
)

type containerdInspection struct {
	ID, Name, Image string
	Created         time.Time
	RestartCount    int
	Config          struct{ Labels map[string]string }
	State           struct {
		Status    string
		Pid       int
		OOMKilled bool
		ExitCode  int
		StartedAt string
		Health    *struct{ Status string }
	}
}

func (c containerdSource) candidates(ctx context.Context) ([]string, error) {
	ids := map[string]bool{}
	scan := func(project string) error {
		args := []string{"ps", "--all", "--no-trunc", "--format=json"}
		if project != "" {
			args = append(args, "--filter", "label="+projectLabel+"="+project)
		}
		data, err := c.guestCommand(ctx, "nerdctl", "", args...)
		if err != nil {
			return err
		}
		reader := json.NewDecoder(bytes.NewReader(data))
		for {
			var row struct{ ID, Names, Name string }
			err := reader.Decode(&row)
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return errObservation
			}
			name := strings.TrimPrefix(row.Names, "/")
			if name == "" {
				name = strings.TrimPrefix(row.Name, "/")
			}
			if name == "" {
				name = row.ID
			}
			if project == "" && !hasName(c.Containers, name) {
				continue
			}
			if !validLabel.MatchString(row.ID) {
				return errObservation
			}
			ids[row.ID] = true
			if len(ids) > maxMonitoredContainers {
				return errObservation
			}
		}
	}
	if len(c.Containers) != 0 {
		if err := scan(""); err != nil {
			return nil, err
		}
	}
	for _, project := range c.Projects {
		if err := scan(project); err != nil {
			return nil, err
		}
	}
	return slices.Sorted(maps.Keys(ids)), nil
}

func (c containerdSource) inspect(ctx context.Context, ids []string) (map[string]containerdInspection, error) {
	result := make(map[string]containerdInspection, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	if len(ids) > maxMonitoredContainers {
		return nil, errObservation
	}
	for _, id := range ids {
		if !validLabel.MatchString(id) {
			return nil, errObservation
		}
	}
	// A batch cap bounds the output of inspect on containers with large metadata.
	for offset := 0; offset < len(ids); offset += 16 {
		requested := ids[offset:min(offset+16, len(ids))]
		args := append([]string{"inspect", "--type=container", "--mode=dockercompat"}, requested...)
		raw, err := c.guestCommand(ctx, "nerdctl", "", args...)
		if err != nil {
			return nil, err
		}
		var items []containerdInspection
		if err := json.Unmarshal(raw, &items); err != nil || len(items) != len(requested) {
			return nil, errObservation
		}
		for _, item := range items {
			if !slices.Contains(requested, item.ID) || item.Created.IsZero() {
				return nil, errObservation
			}
			if _, exists := result[item.ID]; exists {
				return nil, errObservation
			}
			result[item.ID] = item
		}
	}
	return result, nil
}

func (c containerdSource) allows(item containerdInspection) bool {
	if project := item.Config.Labels[projectLabel]; project != "" {
		return hasName(c.Projects, project)
	}
	name := strings.TrimPrefix(item.Name, "/")
	if name == "" {
		name = item.ID
	}
	return hasName(c.Containers, name)
}

func (i containerdInspection) hasDedicatedNetwork() bool {
	var networks []string
	if json.Unmarshal([]byte(i.Config.Labels["nerdctl/networks"]), &networks) != nil || len(networks) == 0 {
		return false
	}
	for _, name := range networks {
		if name == "host" || name == "none" || !validLabel.MatchString(name) {
			return false
		}
	}
	return true
}

func (c containerdSource) container(item containerdInspection) MonitoredContainer {
	id := digest([]byte(c.identity() + "\x00" + item.ID + "\x00" + item.Created.UTC().Format(time.RFC3339Nano)))
	result := MonitoredContainer{ID: id, Name: strings.TrimPrefix(item.Name, "/"),
		Project: item.Config.Labels[projectLabel], Created: item.Created, State: item.State.Status,
		Restarts: item.RestartCount, OOMKilled: item.State.OOMKilled, Health: "none"}
	if result.Name == "" {
		result.Name = item.ID
	}
	if result.Project != "" {
		result.Service = item.Config.Labels[serviceLabel]
	}
	if value, ok := strings.CutPrefix(item.Image, "sha256:"); ok && validSHA(value) {
		result.ImageID = value
	}
	if at, err := time.Parse(time.RFC3339Nano, item.State.StartedAt); err == nil && !at.Before(item.Created) {
		result.Started = &at
	}
	if item.State.Health != nil && item.State.Health.Status != "" {
		result.Health = item.State.Health.Status
	}
	switch result.State {
	case "", "unknown":
		result.State = "unknown"
	case "stopped":
		result.State = "exited"
	case "pausing":
		result.State = "paused"
	}
	if result.State == "exited" || result.State == "dead" {
		result.ExitCode = &item.State.ExitCode
	}
	return result
}

func (i containerdInspection) sameTask(other containerdInspection) bool {
	return i.ID == other.ID && i.Created.Equal(other.Created) && i.State.Pid > 0 && i.State.Pid == other.State.Pid &&
		i.State.StartedAt == other.State.StartedAt
}
