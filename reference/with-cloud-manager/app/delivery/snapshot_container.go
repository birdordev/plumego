package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
)

type snapshotContainer struct {
	EngineID     string `json:"engine_id"`
	EngineSocket string `json:"engine_socket"`
	DockerBinary string `json:"docker_binary"`
	ContainerID  string `json:"container_id"`
	Image        string `json:"image"`
}

func (p snapshotContainer) valid() bool {
	return identifier(p.EngineID) && safeAbsolute(p.EngineSocket) && safeAbsolute(p.DockerBinary) &&
		containerIDPattern.MatchString(p.ContainerID) && imagePattern.MatchString(p.Image)
}

func (p snapshotContainer) docker(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, p.DockerBinary, append([]string{"--host", "unix://" + p.EngineSocket}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	return cmd
}

func (p snapshotContainer) incarnation(ctx context.Context) (string, error) {
	engine, err := p.docker(ctx, "info", "--format", "{{.ID}}").Output()
	if err != nil || strings.TrimSpace(string(engine)) != p.EngineID {
		return "", errors.Join(errors.New("snapshot engine identity does not match"), err)
	}
	doc, err := p.docker(ctx, "inspect", "--type=container", p.ContainerID).Output()
	var state []struct {
		ID     string
		Config struct{ Image string }
		State  struct {
			Running   bool
			StartedAt string
		}
	}
	if err != nil || len(doc) > 128<<10 {
		return "", errors.Join(errors.New("snapshot source container inspection failed"), err)
	}
	if err := json.Unmarshal(doc, &state); err != nil {
		return "", err
	}
	if len(state) != 1 ||
		state[0].ID != p.ContainerID || !state[0].State.Running || state[0].Config.Image != p.Image || state[0].State.StartedAt == "" {
		return "", errors.New("snapshot source container does not match")
	}
	return state[0].State.StartedAt, nil
}
