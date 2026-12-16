package localruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

const ComposeUsage = "local-compose plan PROFILE PROJECT {install,start,stop,recreate,rollback}|local-compose plan-volume PROFILE PROJECT VOLUME"

var errComposePlan = errors.New("cannot verify the Compose deployment plan")

type ComposeProfile struct {
	Runtime     string `json:"runtime,omitempty"`
	Binary      string `json:"binary"`
	Socket      string `json:"socket"`
	EngineID    string `json:"engine_id"`
	Directory   string `json:"directory"`
	Project     string `json:"project"`
	File        string `json:"file"`
	Environment string `json:"environment"`
	Version     string `json:"version,omitempty"`
}

type ComposePlan struct {
	Runtime      string   `json:"runtime,omitempty"`
	Project      string   `json:"project"`
	Version      string   `json:"version,omitempty"`
	Action       string   `json:"action"`
	Services     []string `json:"services"`
	EngineSHA256 string   `json:"engine_sha256"`
	ConfigSHA256 string   `json:"config_sha256"`
	PlanSHA256   string   `json:"plan_sha256"`
}

func ValidComposeCommand(args []string) bool {
	if len(args) != 4 || !cleanAbsolute(args[1]) || !validLabel.MatchString(args[2]) {
		return false
	}
	switch args[0] {
	case "plan":
		return len(composeSteps(args[3])) != 0
	case "plan-volume":
		return validLabel.MatchString(args[3])
	default:
		return false
	}
}

func RunCompose(ctx context.Context, args []string, output io.Writer) error {
	if !ValidComposeCommand(args) {
		return ErrInvalid
	}
	data, err := privateFile(args[1], 4096)
	if err != nil {
		return err
	}
	profile, err := decodeComposeProfile(data, args[2])
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client, close, err := localDockerClient(profile.Socket)
	if err != nil {
		return err
	}
	defer close()
	if args[0] == "plan-volume" {
		plan, err := previewComposeVolume(ctx, client, profile, args[3], nil)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(plan)
	}

	if args[3] == "install" {
		if err := verifyComposeProjectEmpty(ctx, client, profile.Project); err != nil {
			return err
		}
	}
	plan, err := planCompose(ctx, profile, args[3], func(ctx context.Context) error {
		return profile.verifyEngine(ctx, client)
	}, profile.run)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(plan)
}

func decodeComposeProfile(data []byte, project string) (ComposeProfile, error) {
	var profile ComposeProfile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var extra json.RawMessage
	if decoder.Decode(&profile) != nil || decoder.Decode(&extra) != io.EOF || profile.Project != project ||
		!delivery.ValidComposeRuntime(profile.Runtime) || !validAssetID.MatchString(profile.EngineID) ||
		profile.Version != "" && !validLabel.MatchString(profile.Version) {
		return ComposeProfile{}, errConfig
	}
	if profile.Runtime == "docker" {
		profile.Runtime = ""
	}
	for _, path := range []string{profile.Binary, profile.Socket, profile.Directory, profile.File, profile.Environment} {
		if !cleanAbsolute(path) {
			return ComposeProfile{}, errConfig
		}
	}
	for _, path := range []string{profile.File, profile.Environment} {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return ComposeProfile{}, errConfig
		}
		dir, err := filepath.EvalSymlinks(profile.Directory)
		if err != nil || !strings.HasPrefix(resolved, dir+string(os.PathSeparator)) {
			return ComposeProfile{}, errConfig
		}
	}
	return profile, nil
}

type composeRunner func(context.Context, ...string) ([]byte, error)

func planCompose(ctx context.Context, profile ComposeProfile, action string, checkEngine func(context.Context) error, run composeRunner) (ComposePlan, error) {
	if err := checkEngine(ctx); err != nil {
		return ComposePlan{}, err
	}
	config, err := run(ctx, "config", "--format", "json")
	if err != nil {
		return ComposePlan{}, err
	}
	plan, err := describeComposePlan(profile, action, config)
	if err != nil {
		return ComposePlan{}, err
	}
	if err := dryRunCompose(ctx, run, action); err != nil {
		return ComposePlan{}, err
	}
	if err := checkEngine(ctx); err != nil {
		return ComposePlan{}, err
	}
	finalConfig, err := run(ctx, "config", "--format", "json")
	if err != nil {
		return ComposePlan{}, err
	}
	if digest(finalConfig) != plan.ConfigSHA256 {
		return ComposePlan{}, errComposePlan
	}
	return plan, nil
}

func dryRunCompose(ctx context.Context, run composeRunner, action string) error {
	steps := composeSteps(action)
	if steps == nil {
		return errComposePlan
	}
	_, err := run(ctx, append([]string{"--dry-run"}, steps...)...)
	return err
}

func describeComposePlan(profile ComposeProfile, action string, config []byte) (ComposePlan, error) {
	plan, _, err := resolveComposePlan(profile, action, config)
	return plan, err
}

func resolveComposePlan(profile ComposeProfile, action string, config []byte) (ComposePlan, *composeVersionProbe, error) {
	var resolved struct {
		Name     string
		Services map[string]composeProbeService
	}
	if err := json.Unmarshal(config, &resolved); err != nil {
		return ComposePlan{}, nil, errors.Join(errComposePlan, err)
	}
	if resolved.Name != profile.Project || len(resolved.Services) == 0 || len(resolved.Services) > 100 {
		return ComposePlan{}, nil, errComposePlan
	}
	probe, err := composeVersionProbeFrom(resolved.Services)
	if err != nil {
		return ComposePlan{}, nil, err
	}
	if probe != nil && !delivery.IsComposeRevision(profile.Version) && probe.version != profile.Version {
		return ComposePlan{}, nil, errComposePlan
	}
	services := make([]string, 0, len(resolved.Services))
	for service := range resolved.Services {
		if !validLabel.MatchString(service) {
			return ComposePlan{}, nil, errComposePlan
		}
		services = append(services, service)
	}
	sort.Strings(services)
	plan := ComposePlan{Project: resolved.Name, Version: profile.Version, Action: action, Services: services,
		Runtime: profile.Runtime, EngineSHA256: digest([]byte(profile.EngineID)), ConfigSHA256: digest(config)}
	data, err := json.Marshal(plan)
	if err != nil {
		return ComposePlan{}, nil, err
	}
	plan.PlanSHA256 = digest(data)
	return plan, probe, nil
}

func (plan ComposePlan) ArtifactDigest() string {
	if plan.Runtime == "podman" {
		return digest([]byte(strings.Join([]string{"podman-compose", plan.EngineSHA256, plan.ConfigSHA256}, "\x00")))
	}
	return plan.ConfigSHA256
}

func (p ComposeProfile) matchesEngine(ctx context.Context, client *http.Client) bool {
	return p.verifyEngine(ctx, client) == nil
}

func (p ComposeProfile) verifyEngine(ctx context.Context, client *http.Client) error {
	if p.Runtime == "podman" {
		observed, err := runtimeIdentity(ctx, client, p.Runtime)
		if err != nil {
			return err
		}
		if observed != p.EngineID {
			return errComposePlan
		}
		return nil
	}
	var engine struct{ ID string }
	if err := dockerGet(ctx, client, "http://docker", "/info", "", &engine); err != nil {
		return err
	}
	if engine.ID != p.EngineID {
		return errComposePlan
	}
	return nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (profile ComposeProfile) run(ctx context.Context, command ...string) ([]byte, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.Join(errComposePlan, err)
	}
	args := []string{"--project-directory", profile.Directory, "--project-name", profile.Project, "--file", profile.File,
		"--env-file", profile.Environment, "--ansi", "never"}
	cmd := exec.CommandContext(ctx, profile.Binary, append(args, command...)...)
	cmd.Dir = profile.Directory
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "LC_ALL=C", "DOCKER_HOST=unix://" + profile.Socket}
	cmd.WaitDelay = time.Second
	stdout := limitedOutput{left: 512 << 10}
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		// 命令对象可能包含部署路径。保留退出状态并省略命令与进程输出。
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, errors.Join(errComposePlan, &exec.ExitError{ProcessState: exit.ProcessState})
		}
		if ctx.Err() != nil {
			return nil, errors.Join(errComposePlan, ctx.Err())
		}
		return nil, errors.Join(errComposePlan, errors.New("could not run Compose or capture bounded output"))
	}
	return stdout.Bytes(), nil
}
