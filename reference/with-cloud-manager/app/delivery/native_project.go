package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// 保留一分钟发布时限内的候选启动和就绪检查时间。
const maxProjectStopTimeoutSeconds = 30

var unitDirectivePath = regexp.MustCompile(`^/[a-zA-Z0-9._/-]+$`)

type ProjectRuntime struct {
	Kind   string `json:"kind"`
	Suffix string `json:"suffix,omitempty"`
}

func ProjectRuntimes() []ProjectRuntime {
	return []ProjectRuntime{
		{Kind: "go"}, {Kind: "java", Suffix: ".jar"}, {Kind: "nodejs", Suffix: ".js"}, {Kind: "php", Suffix: ".php"},
		{Kind: "python", Suffix: ".py"}, {Kind: "dotnet", Suffix: ".dll"}, {Kind: "generic"},
	}
}

type NativeProject struct {
	Name               string   `json:"name"`
	Version            string   `json:"version"`
	Kind               string   `json:"kind"`
	User               string   `json:"user"`
	Artifact           string   `json:"artifact"`
	ArtifactSHA        string   `json:"artifact_sha256"`
	Runtime            string   `json:"runtime_binary,omitempty"`
	RuntimeSHA         string   `json:"runtime_sha256,omitempty"`
	Work               string   `json:"work_dir"`
	Data               string   `json:"data_dir"`
	ExposeData         bool     `json:"expose_data_dir,omitempty"`
	Environment        string   `json:"environment_file,omitempty"`
	Arguments          []string `json:"arguments,omitempty"`
	MemoryMiB          int      `json:"memory_mib"`
	CPUMilli           int      `json:"cpu_milli"`
	StopTimeoutSeconds int      `json:"stop_timeout_seconds,omitempty"`
}

type ProjectUnit struct {
	Name   string `json:"unit"`
	SHA256 string `json:"fragment_sha256"`
	Unit   string `json:"unit_content"`
}

func PrepareProjectUnit(ctx context.Context, profile string) (ProjectUnit, error) {
	var project NativeProject
	if err := DecodeFile(profile, &project); err != nil {
		return ProjectUnit{}, err
	}
	return prepareProjectUnit(ctx, project)
}

func prepareProjectUnit(ctx context.Context, project NativeProject) (ProjectUnit, error) {
	return composeProjectUnit(project, func(path, digest string, executable bool) error {
		return checkProjectArtifact(ctx, path, digest, executable)
	})
}

func composeProjectUnit(project NativeProject, checkArtifact func(string, string, bool) error) (ProjectUnit, error) {
	if !namePattern.MatchString(project.Name) || len(project.Name) > 52 || !versionPattern.MatchString(project.Version) ||
		!sqlNamePattern.MatchString(project.User) || (project.User == "root" || project.User == "nobody") || !validUnitPath(project.Work) || !validUnitPath(project.Data) ||
		!disjointSnapshotLocations(project.Work, project.Data) || project.MemoryMiB < 16 || project.MemoryMiB > 1048576 ||
		project.CPUMilli < 100 || project.CPUMilli > 128000 || !validProjectStopTimeout(project.StopTimeoutSeconds) || len(project.Arguments) > 32 {
		return ProjectUnit{}, errors.New("invalid native project settings")
	}
	if relative, err := filepath.Rel(project.Work, project.Artifact); err != nil || !ValidWorkspacePath(filepath.ToSlash(relative)) {
		return ProjectUnit{}, errors.New("project artifact must belong to the working directory")
	}
	if project.Environment != "" {
		info, err := os.Lstat(project.Environment)
		if !validUnitPath(project.Environment) || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return ProjectUnit{}, errors.New("project environment reference must be a protected regular file")
		}
	}
	command, err := project.arguments(checkArtifact)
	if err != nil {
		return ProjectUnit{}, err
	}
	unit := renderProjectUnit(project, command)
	return ProjectUnit{Name: "plumego-site-" + project.Name + ".service", SHA256: sum([]byte(unit)), Unit: unit}, nil
}

func (p NativeProject) arguments(checkArtifact func(string, string, bool) error) ([]string, error) {
	start := []string{}
	suffix := ""
	switch p.Kind {
	case "go", "generic":
		if p.Runtime != "" || p.RuntimeSHA != "" {
			return nil, errors.New("native artifacts must be executable")
		}
	case "java":
		start, suffix = []string{p.Runtime, "-jar"}, ".jar"
	case "nodejs":
		start, suffix = []string{p.Runtime}, ".js"
		if strings.HasSuffix(p.Artifact, ".mjs") || strings.HasSuffix(p.Artifact, ".cjs") {
			suffix = filepath.Ext(p.Artifact)
		}
	case "php":
		start, suffix = []string{p.Runtime}, ".php"
	case "python":
		start, suffix = []string{p.Runtime, "-I", "-B"}, ".py"
	case "dotnet":
		start, suffix = []string{p.Runtime}, ".dll"
	default:
		return nil, errors.New("unsupported native project runtime")
	}
	if err := checkArtifact(p.Artifact, p.ArtifactSHA, len(start) == 0); err != nil {
		return nil, err
	}
	if len(start) > 0 {
		if filepath.Ext(p.Artifact) != suffix {
			return nil, errors.New("project artifact type does not match runtime")
		}
		if err := checkArtifact(p.Runtime, p.RuntimeSHA, true); err != nil {
			return nil, err
		}
	}
	command := append(start, p.Artifact)
	for _, arg := range p.Arguments {
		if len(arg) > 1024 || strings.ContainsAny(arg, "\x00\r\n") {
			return nil, errors.New("invalid project argument")
		}
		command = append(command, arg)
	}
	return command, nil
}

func checkProjectArtifact(ctx context.Context, path, checksum string, executable bool) error {
	if !safeAbsolute(path) || !hexDigestPattern.MatchString(checksum) {
		return errors.New("project requires a pinned artifact or runtime")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	original, err := os.Lstat(path)
	current, stateErr := file.Stat()
	if err != nil || stateErr != nil || !os.SameFile(original, current) || !current.Mode().IsRegular() ||
		current.Size() > 2<<30 || (executable && current.Mode().Perm()&0111 == 0) {
		return errors.New("invalid project artifact or runtime file")
	}
	hash := sha256.New()
	stream := &snapshotWriter{ctx: ctx, dst: hash}
	n, err := io.Copy(stream, io.LimitReader(file, current.Size()+1))
	if err != nil || n != current.Size() || hex.EncodeToString(hash.Sum(nil)) != checksum {
		return errors.New("project artifact checksum mismatch")
	}
	return nil
}

func renderProjectUnit(project NativeProject, command []string) string {
	for i, arg := range command {
		command[i] = unitArgument(arg)
	}
	var unit strings.Builder
	fmt.Fprintf(&unit, "[Unit]\nDescription=Plumego site project %s (%s)\nAfter=network.target\n\n[Service]\nType=exec\nUser=%s\n", project.Name, project.Version, project.User)
	fmt.Fprintf(&unit, "WorkingDirectory=%s\nExecStart=:%s\n", project.Work, strings.Join(command, " "))
	if project.Environment != "" {
		fmt.Fprintf(&unit, "EnvironmentFile=%s\n", project.Environment)
	}
	if project.ExposeData {
		fmt.Fprintf(&unit, "Environment=PLUMEGO_PROJECT_DATA=%s\n", project.Data)
	}
	fmt.Fprintf(&unit, "ProtectSystem=strict\nProtectHome=read-only\nPrivateTmp=yes\nNoNewPrivileges=yes\nReadWritePaths=%s\n", project.Data)
	fmt.Fprintf(&unit, "MemoryMax=%dM\nCPUQuota=%d.%d%%\nRestart=on-failure\nRestartSec=2s\n", project.MemoryMiB, project.CPUMilli/10, project.CPUMilli%10)
	if project.StopTimeoutSeconds != 0 {
		fmt.Fprintf(&unit, "TimeoutStopSec=%ds\n", project.StopTimeoutSeconds)
	}
	unit.WriteString("\n[Install]\nWantedBy=multi-user.target\n")
	return unit.String()
}

func validProjectStopTimeout(seconds int) bool {
	return seconds >= 0 && seconds <= maxProjectStopTimeoutSeconds
}

func unitArgument(value string) string {
	return strconv.Quote(strings.ReplaceAll(value, "%", "%%"))
}

func validUnitPath(path string) bool {
	return safeAbsolute(path) && unitDirectivePath.MatchString(path)
}
