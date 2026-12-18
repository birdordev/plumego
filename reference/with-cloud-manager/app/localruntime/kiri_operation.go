package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/kiri"
)

const kiriKind = "site-kiri"

var kiriName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
var kiriCommit = regexp.MustCompile(`^[a-f0-9]{40}$`)

// 站点私有配置决定允许的动作与程序，中央只持有审核所需的公开字段和摘要。
type kiriProfile struct {
	Name           string `json:"name"`
	Action         string `json:"action"`
	Version        string `json:"version"`
	Target         string `json:"target"`
	Binary         string `json:"binary"`
	Docker         string `json:"docker"`
	Home           string `json:"home"`
	Distro         string `json:"distro,omitempty"`
	Seconds        int    `json:"seconds,omitempty"`
	Port           int    `json:"port,omitempty"`
	PasswordFile   string `json:"password_file,omitempty"`
	User           int    `json:"uid,omitempty"`
	Directory      string `json:"directory,omitempty"`
	Repository     string `json:"repository,omitempty"`
	Commit         string `json:"commit,omitempty"`
	Git            string `json:"git,omitempty"`
	AppPort        int    `json:"app_port,omitempty"`
	LinkFile       string `json:"link_file,omitempty"`
	ClusterProfile string `json:"cluster_profile,omitempty"`
}
type kiriJob struct {
	kiriProfile
	engine            dockerSource
	client            *http.Client
	baseline, started string
	journal           string
	pending           kiriRecovery
}

func kiriState(action string) string {
	switch action {
	case "machine-create", "machine-start", "k3s-start":
		return "running"
	case "machine-stop", "k3s-stop":
		return "stopped"
	case "machine-delete", "k3s-delete":
		return "absent"
	case "logs", "terminal", "files", "files-write", "preview", "share", "machine-lease":
		return "closed"
	}
	return ""
}

func (p kiriProfile) valid() bool {
	if !validLabel.MatchString(p.Name) || !validLabel.MatchString(p.Version) || !validLabel.MatchString(p.Target) || !cleanAbsolute(p.Binary) || !cleanAbsolute(p.Docker) || !cleanAbsolute(p.Home) || kiriState(p.Action) == "" {
		return false
	}
	timed := kiriState(p.Action) == "closed"
	if (!timed || p.Action == "machine-lease") && p.Port != 0 {
		return false
	}
	if timed && (p.Seconds < 10 || p.Seconds > 3600) || !timed && p.Seconds != 0 {
		return false
	}
	switch {
	case strings.HasPrefix(p.Action, "machine-"):
		return kiriName.MatchString(p.Target) && (p.Action != "machine-create" && p.Action != "machine-lease" || slices.Contains([]string{"ubuntu", "debian", "alpine", "fedora", "arch", "rocky", "opensuse"}, p.Distro))
	case strings.HasPrefix(p.Action, "k3s-"):
		return p.Target == "kiri-k8s" && (p.ClusterProfile == "" || cleanAbsolute(p.ClusterProfile))
	case p.Action == "preview" || p.Action == "share":
		return kiriName.MatchString(p.Target) && cleanAbsolute(p.Git) && cleanAbsolute(p.Repository) && kiriCommit.MatchString(p.Commit) && p.AppPort >= 1024 && p.AppPort <= 65535 && p.Port >= 1024 && p.Port <= 65535 &&
			(p.Action == "preview" || cleanAbsolute(p.PasswordFile) && cleanAbsolute(p.LinkFile))
	default:
		return p.Port >= 1024 && p.Port <= 65535 && cleanAbsolute(p.PasswordFile) && p.User > 0 && p.User <= 65535 &&
			(!strings.HasPrefix(p.Action, "files") || cleanAbsolute(p.Directory))
	}
}

func readKiriProfile(path string) (kiriProfile, error) {
	var p kiriProfile
	raw, err := privateFile(path, 16384)
	if err != nil {
		return p, errConfig
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || !p.valid() {
		return p, errConfig
	}
	return p, nil
}

func (j kiriJob) command(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = []string{"HOME=" + j.Home, "PATH=/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin", "LC_ALL=C", "KIRI_DATA_DIR=" + filepath.Dir(filepath.Dir(j.engine.Socket)), "DOCKER_HOST=unix://" + j.engine.Socket}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}
func (j kiriJob) docker(ctx context.Context, args ...string) *exec.Cmd {
	return j.command(ctx, j.Docker, append([]string{"--host", "unix://" + j.engine.Socket}, args...)...)
}
func (j kiriJob) verify(ctx context.Context) bool {
	id, err := runtimeIdentity(ctx, j.client, "docker")
	return err == nil && strings.HasPrefix(id, kiri.Prefix) && id == j.engine.EngineID
}

type kiriInstance struct {
	ID, Name   string
	Config     struct{ Labels map[string]string }
	HostConfig struct {
		Privileged  bool
		NetworkMode string
	}
	State struct{ Status, StartedAt string }
}

func (j kiriJob) instance(ctx context.Context) (kiriInstance, error) {
	var v kiriInstance
	name := j.Target
	if strings.HasPrefix(j.Action, "machine-") {
		name = "machine-" + name
	}
	err := dockerGet(ctx, j.client, "http://docker", "/containers/"+name+"/json", "", &v)
	if errors.Is(err, errDockerAbsent) {
		return kiriInstance{}, nil
	}
	if err != nil || !validSHA(v.ID) || strings.TrimPrefix(v.Name, "/") != name {
		return v, errObservation
	}
	switch {
	case strings.HasPrefix(j.Action, "machine-"):
		if v.Config.Labels["dev.kiri.machine"] != j.Target {
			return v, errObservation
		}
	case strings.HasPrefix(j.Action, "k3s-"):
		if v.Config.Labels["dev.kiri.k8s"] != "1" {
			return v, errObservation
		}
	default:
		if !j.engine.allowsContainer(v.Config.Labels, []string{name}) || v.HostConfig.Privileged || v.HostConfig.NetworkMode == "host" || v.Config.Labels["dev.kiri.machine"] != "" || v.Config.Labels["dev.kiri.k8s"] != "" {
			return v, errObservation
		}
	}
	return v, nil
}

func (j *kiriJob) plan(ctx context.Context) (OperationPlan, error) {
	if !j.verify(ctx) {
		return OperationPlan{}, ErrConflict
	}
	p := OperationPlan{Kind: kiriKind, Target: j.Name, Action: j.Action, Version: j.Version, Resource: j.Target, Size: int64(j.Seconds)}
	raw, err := json.Marshal(j.kiriProfile)
	if err != nil {
		return OperationPlan{}, err
	}
	if j.ClusterProfile != "" {
		cluster, err := privateFile(j.ClusterProfile, 40<<10)
		if err != nil {
			return OperationPlan{}, errConfig
		}
		if _, err := loadKubernetesSource(j.ClusterProfile); err != nil {
			return OperationPlan{}, errConfig
		}
		raw = append(raw, []byte(digest(cluster))...)
	}
	if j.Action == "share" || j.Action == "logs" || j.Action == "terminal" || strings.HasPrefix(j.Action, "files") {
		if _, err := kiriKey(j.PasswordFile); err != nil {
			return OperationPlan{}, errConfig
		}
	}
	p.ArtifactSHA256 = digest(append(raw, []byte(j.engine.EngineID)...))
	if j.Action == "preview" || j.Action == "share" {
		p.Source = j.Commit
		p.BaselineSHA256 = digest([]byte(j.Commit))
	} else {
		v, err := j.instance(ctx)
		if err != nil {
			return OperationPlan{}, err
		}
		j.baseline = v.ID
		j.started = v.State.StartedAt
		if j.Action == "machine-create" || j.Action == "machine-lease" {
			if v.ID != "" {
				return OperationPlan{}, ErrConflict
			}
			p.Source = j.Distro
		} else if j.Action != "k3s-start" && v.ID == "" {
			return OperationPlan{}, ErrConflict
		}
		if kiriState(j.Action) == "closed" && j.Action != "machine-lease" && (v.State.Status != "running" || v.State.StartedAt == "") {
			return OperationPlan{}, ErrConflict
		}
		p.BaselineSHA256 = digest([]byte(v.ID + "\x00" + v.State.Status + "\x00" + v.State.StartedAt))
	}
	if j.Port != 0 {
		p.Manifest = strconv.Itoa(j.Port)
	}
	p.SHA256 = kiriPlanHash(p)
	if !p.valid() {
		return OperationPlan{}, ErrInvalid
	}
	return p, nil
}
func kiriPlanHash(p OperationPlan) string {
	p.SHA256 = ""
	raw, _ := json.Marshal(p)
	return digest(raw)
}
func (p OperationPlan) validKiri() bool {
	if kiriState(p.Action) == "" || !validLabel.MatchString(p.Version) || !validLabel.MatchString(p.Resource) || !validSHA(p.BaselineSHA256) || !validSHA(p.ArtifactSHA256) || p.Generation != "" || p.Origin != "" || p.SHA256 != kiriPlanHash(p) {
		return false
	}
	timed := kiriState(p.Action) == "closed"
	if timed && (p.Size < 10 || p.Size > 3600) || !timed && p.Size != 0 {
		return false
	}
	if timed && p.Action != "machine-lease" {
		port, err := strconv.Atoi(p.Manifest)
		if err != nil || port < 1024 || port > 65535 || strconv.Itoa(port) != p.Manifest {
			return false
		}
	} else if p.Manifest != "" {
		return false
	}
	switch p.Action {
	case "preview", "share":
		return kiriCommit.MatchString(p.Source)
	case "machine-create", "machine-lease":
		return validLabel.MatchString(p.Source)
	default:
		return p.Source == ""
	}
}
func (cfg collectorConfig) openKiri(name string) (*kiriJob, func(), error) {
	if cfg.Docker == nil || !strings.HasPrefix(cfg.Docker.EngineID, kiri.Prefix) || !strings.HasSuffix(cfg.Docker.Socket, "/run/docker.sock") {
		return nil, nil, errConfig
	}
	var selected kiriProfile
	for _, path := range cfg.KiriProfiles {
		p, err := readKiriProfile(path)
		if err != nil {
			return nil, nil, err
		}
		if p.Name == name {
			if selected.Name != "" {
				return nil, nil, errConfig
			}
			selected = p
		}
	}
	if selected.Name == "" {
		return nil, nil, errConfig
	}
	client, closeClient, err := localDockerClient(cfg.Docker.Socket)
	if err != nil {
		return nil, nil, err
	}
	return &kiriJob{journal: cfg.OperationJournal, kiriProfile: selected, engine: *cfg.Docker, client: client}, closeClient, nil
}
func ValidKiriCommand(args []string) bool {
	return len(args) == 4 && args[0] == "plan" && cleanAbsolute(args[1]) && validLabel.MatchString(args[2]) && validLabel.MatchString(args[3])
}
func RunKiri(ctx context.Context, args []string, out io.Writer) error {
	if !ValidKiriCommand(args) {
		return ErrInvalid
	}
	cfg, err := readCollectorConfig(args[1])
	if err != nil {
		return err
	}
	j, closeClient, err := cfg.openKiri(args[2])
	if err != nil {
		return err
	}
	defer closeClient()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	plan, err := j.plan(ctx)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(OperationInput{ID: args[3], Plan: plan})
}

func kiriOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool) {
	if !op.Plan.valid() || op.Plan.Kind != kiriKind {
		return "", false
	}
	j, closeClient, err := cfg.openKiri(op.Plan.Target)
	if err != nil {
		return "", false
	}
	defer closeClient()
	if !execute {
		return "", false
	}
	plan, err := j.plan(ctx)
	if err != nil || plan != op.Plan || gate == nil || !gate.allowed(ctx) {
		return "", false
	}
	// 等待授权期间站点可能撤销或替换了配置。
	j, release, err := cfg.openKiri(op.Plan.Target)
	if err != nil {
		return "", false
	}
	defer release()
	latest, err := j.plan(ctx)
	if err != nil || latest != plan {
		return "", false
	}
	if j.journal != "" {
		if _, err := os.Lstat(j.recoveryPath()); !errors.Is(err, os.ErrNotExist) {
			return "", false
		}
	}
	switch j.Action {
	case "logs", "terminal", "files", "files-write":
		return j.serveTools(ctx)
	case "preview", "share":
		return j.preview(ctx, op)
	default:
		return j.environment(ctx)
	}
}

// 只在现场回读成功后登记完成记录；失联后的观察不得重新打开终端或隧道。
func (a agent) runKiri(ctx context.Context, op Operation, execute bool, gate operationGate) (string, bool) {
	if a.journal == nil {
		return "", false
	}
	scope := a.journalScope + "\x00kiri-complete"
	if !execute {
		if a.journal.verify(scope, op) == nil {
			return kiriState(op.Plan.Action), false
		}
		return "", false
	}
	state, sent := kiriOperation(ctx, a.config, op, true, gate)
	if op.Plan.matchesState(state) {
		if _, err := a.journal.reserve(scope, op); err != nil {
			return "", true
		}
	}
	return state, sent
}
