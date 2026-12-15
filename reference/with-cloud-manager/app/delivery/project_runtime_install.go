package delivery

import (
	"context"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	projectRuntimeMaxArchive = 1 << 30
	projectRuntimeMaxTree    = 2 << 30
	projectRuntimeMaxEntries = 100000
	projectRuntimeReceipt    = "receipt.json"
)

var errProjectRuntime = errors.New("cannot verify native project runtime installation")

type ProjectRuntimeInstallProfile struct {
	Kind       string `json:"kind"`
	Version    string `json:"version"`
	Arch       string `json:"arch"`
	HostSHA256 string `json:"host_sha256"`
	Root       string `json:"root"`
	Archive    string `json:"archive"`
	ArchiveSHA string `json:"archive_sha256"`
	Prefix     string `json:"archive_prefix,omitempty"`
	Binary     string `json:"binary"`
}

type ProjectRuntimeInstallPlan struct {
	Kind       string `json:"kind"`
	Version    string `json:"version"`
	Arch       string `json:"arch"`
	HostSHA256 string `json:"host_sha256"`
	ArchiveSHA string `json:"archive_sha256"`
	Prefix     string `json:"archive_prefix,omitempty"`
	Binary     string `json:"runtime_binary"`
	PlanSHA256 string `json:"plan_sha256"`
}

type ProjectRuntimeInstallReceipt struct {
	ProjectRuntimeInstallPlan
	RuntimeSHA256 string `json:"runtime_sha256"`
	TreeSHA256    string `json:"tree_sha256"`
}

func PlanProjectRuntimeInstall(ctx context.Context, profile string) (ProjectRuntimeInstallPlan, error) {
	p, plan, err := loadProjectRuntimePlan(profile)
	if err != nil {
		return ProjectRuntimeInstallPlan{}, err
	}
	if err := p.verifyArchive(ctx); err != nil {
		return ProjectRuntimeInstallPlan{}, err
	}
	return plan, nil
}

func (p ProjectRuntimeInstallProfile) verifyArchive(ctx context.Context) error {
	archive, size, err := p.openArchive()
	if err != nil {
		return err
	}
	return errors.Join(verifySnapshot(ctx, archive, SnapshotManifest{Bytes: size, SHA256: p.ArchiveSHA}), archive.Close())
}

func InstallProjectRuntime(ctx context.Context, profile, approvedSHA string) (ProjectRuntimeInstallReceipt, error) {
	receipt, _, err := ExecuteProjectRuntimeInstall(ctx, profile, approvedSHA, true, func(context.Context) error { return nil })
	return receipt, err
}

// ExecuteProjectRuntimeInstall 在发布前调用授权函数，观察模式只核验已发布内容。
// 布尔返回值表示发布已获准，随后发生的故障需要通过观察确认实际结果。
func ExecuteProjectRuntimeInstall(ctx context.Context, profile, approvedSHA string, execute bool, authorize func(context.Context) error) (ProjectRuntimeInstallReceipt, bool, error) {
	return executeProjectRuntimeInstall(ctx, profile, approvedSHA, execute, false, authorize)
}

func executeProjectRuntimeInstall(ctx context.Context, profile, approvedSHA string, execute, requireExisting bool, authorize func(context.Context) error) (_ ProjectRuntimeInstallReceipt, _ bool, resultErr error) {
	p, plan, err := loadProjectRuntimePlan(profile)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	if plan.PlanSHA256 != approvedSHA {
		return ProjectRuntimeInstallReceipt{}, false, errProjectRuntime
	}
	target := filepath.Join(p.Kind, p.Version)
	if !execute {
		receipt, err := p.installed(ctx, target, plan)
		return receipt, false, err
	}
	if authorize == nil {
		return ProjectRuntimeInstallReceipt{}, false, errProjectRuntime
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	lock, err := root.Open(".")
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err := waitForDeliveryLock(ctx, lock); err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	return p.install(ctx, root, target, plan, requireExisting, authorize)
}

func loadProjectRuntimePlan(profile string) (ProjectRuntimeInstallProfile, ProjectRuntimeInstallPlan, error) {
	var p ProjectRuntimeInstallProfile
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || !safeAbsolute(profile) ||
		checkRuntimePathOwnership(profile, false) != nil {
		return p, ProjectRuntimeInstallPlan{}, errProjectRuntime
	}
	if err := DecodeFile(profile, &p); err != nil {
		return p, ProjectRuntimeInstallPlan{}, err
	}
	host, err := ServiceHostIdentity()
	if err != nil || p.HostSHA256 != host || p.Arch != runtime.GOARCH || runtimeELFMachine(p.Arch) == elf.EM_NONE ||
		!versionPattern.MatchString(p.Version) || !managedProjectRuntimeKind(p.Kind) || !validUnitPath(p.Root) ||
		!safeAbsolute(p.Archive) || !hexDigestPattern.MatchString(p.ArchiveSHA) || !validProjectRuntimePath(p.Binary) ||
		(p.Prefix != "" && (!validProjectRuntimePath(p.Prefix) || filepath.Base(p.Prefix) != p.Prefix)) ||
		!disjointSnapshotLocations(p.Root, p.Archive) || checkRuntimePathOwnership(p.Root, true) != nil {
		return p, ProjectRuntimeInstallPlan{}, errProjectRuntime
	}
	binary := filepath.Join(p.Root, p.Kind, p.Version, "runtime", p.Binary)
	if !validUnitPath(binary) {
		return p, ProjectRuntimeInstallPlan{}, errProjectRuntime
	}
	plan := ProjectRuntimeInstallPlan{Kind: p.Kind, Version: p.Version, Arch: p.Arch, HostSHA256: host,
		ArchiveSHA: p.ArchiveSHA, Prefix: p.Prefix, Binary: binary}
	plan.PlanSHA256 = plan.Fingerprint()
	return p, plan, nil
}

func (p ProjectRuntimeInstallPlan) Fingerprint() string {
	p.PlanSHA256 = ""
	data, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	return sum(append([]byte("plumego-project-runtime-install-v1\x00"), data...))
}

func (p ProjectRuntimeInstallPlan) Valid() bool {
	if !managedProjectRuntimeKind(p.Kind) || !versionPattern.MatchString(p.Version) || runtimeELFMachine(p.Arch) == elf.EM_NONE ||
		!hexDigestPattern.MatchString(p.HostSHA256) || !hexDigestPattern.MatchString(p.ArchiveSHA) ||
		!validUnitPath(p.Binary) || (p.Prefix != "" && (!validProjectRuntimePath(p.Prefix) || filepath.Base(p.Prefix) != p.Prefix)) ||
		!hexDigestPattern.MatchString(p.PlanSHA256) || p.PlanSHA256 != p.Fingerprint() {
		return false
	}
	_, path, ok := strings.Cut(p.Binary, "/"+p.Kind+"/"+p.Version+"/runtime/")
	return ok && validProjectRuntimePath(path)
}

func managedProjectRuntimeKind(kind string) bool {
	for _, entry := range ProjectRuntimes() {
		if entry.Kind == kind && entry.Kind != "generic" {
			return true
		}
	}
	return false
}

func runtimeELFMachine(arch string) elf.Machine {
	switch arch {
	case "amd64":
		return elf.EM_X86_64
	case "arm64":
		return elf.EM_AARCH64
	default:
		return elf.EM_NONE
	}
}

func checkRuntimePathOwnership(path string, directory bool) error {
	for parent := path; ; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		wantDir := directory || parent != path
		if err != nil || !lnmpRootOwned(info) || wantDir && !info.IsDir() || !wantDir && !info.Mode().IsRegular() {
			return errProjectRuntime
		}
		if info.Mode().Perm()&0022 != 0 && (parent == path || info.Mode()&os.ModeSticky == 0) {
			return errProjectRuntime
		}
		if parent == filepath.Dir(parent) {
			return nil
		}
	}
}

func (p ProjectRuntimeInstallProfile) openArchive() (*os.File, int64, error) {
	if checkRuntimePathOwnership(p.Archive, false) != nil {
		return nil, 0, errProjectRuntime
	}
	file, err := os.Open(p.Archive)
	if err != nil {
		return nil, 0, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > projectRuntimeMaxArchive {
		return nil, 0, errors.Join(errProjectRuntime, file.Close())
	}
	return file, info.Size(), nil
}

func (p ProjectRuntimeInstallProfile) install(ctx context.Context, root *os.Root, target string, plan ProjectRuntimeInstallPlan, requireExisting bool, authorize func(context.Context) error) (_ ProjectRuntimeInstallReceipt, dispatched bool, resultErr error) {
	staged := p.stageName()
	if err := clearProjectRuntimeStage(root, staged); err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	info, err := root.Lstat(p.Kind)
	missing := errors.Is(err, os.ErrNotExist)
	if !missing && (err != nil || !info.IsDir() || !lnmpRootOwned(info) || info.Mode().Perm() != 0755) {
		return ProjectRuntimeInstallReceipt{}, false, errProjectRuntime
	}
	if _, err := root.Lstat(target); err == nil {
		receipt, err := p.installed(ctx, target, plan)
		if err != nil {
			return ProjectRuntimeInstallReceipt{}, false, err
		}
		if err := authorize(ctx); err != nil {
			return ProjectRuntimeInstallReceipt{}, false, err
		}
		current, err := p.installed(ctx, target, plan)
		if err != nil || current != receipt {
			return ProjectRuntimeInstallReceipt{}, false, errors.Join(ErrProjectRuntimeIneligible, err)
		}
		dir := filepath.Join(p.Root, target)
		return receipt, true, errors.Join(syncDeliveryDirectory(dir), syncDeliveryDirectory(filepath.Dir(dir)))
	} else if !errors.Is(err, os.ErrNotExist) {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	if requireExisting {
		return ProjectRuntimeInstallReceipt{}, false, ErrProjectRuntimeIneligible
	}
	if err := root.Mkdir(staged, 0700); err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	defer func() {
		resultErr = errors.Join(resultErr, root.RemoveAll(staged))
	}()
	staging, err := root.OpenRoot(staged)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	defer func() { resultErr = errors.Join(resultErr, staging.Close()) }()
	stage := filepath.Join(p.Root, staged)
	tree := filepath.Join(stage, "version")
	if err := os.Mkdir(tree, 0700); err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	receipt, err := p.stage(ctx, tree, plan)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	if err := authorize(ctx); err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return ProjectRuntimeInstallReceipt{}, false, err
	}
	dispatched, err = p.publishRuntimeVersion(root, staging, info)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, dispatched, err
	}
	return receipt, dispatched, nil
}

func (p ProjectRuntimeInstallProfile) stageName() string {
	return ".runtime-" + p.Kind + "-" + sum([]byte(p.Version))
}

func clearProjectRuntimeStage(root *os.Root, staged string) error {
	info, err := root.Lstat(staged)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil || !info.IsDir() || !lnmpRootOwned(info) || info.Mode().Perm() != 0700:
		return errProjectRuntime
	default:
		return root.RemoveAll(staged)
	}
}

func (p ProjectRuntimeInstallProfile) stage(ctx context.Context, dir string, plan ProjectRuntimeInstallPlan) (_ ProjectRuntimeInstallReceipt, retErr error) {
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.Mkdir(runtimeDir, 0755); err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	root, err := os.OpenRoot(runtimeDir)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if err := p.extract(ctx, root); err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	receipt, err := p.measure(ctx, root, plan, true)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	if err := writeBundleFile(filepath.Join(dir, projectRuntimeReceipt), data); err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	if err := os.Chmod(dir, 0755); err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	return receipt, syncDeliveryDirectory(dir)
}

func (p ProjectRuntimeInstallProfile) installed(ctx context.Context, target string, plan ProjectRuntimeInstallPlan) (_ ProjectRuntimeInstallReceipt, resultErr error) {
	dir := filepath.Join(p.Root, target)
	tree := filepath.Join(dir, "runtime")
	if err := checkRuntimePathOwnership(tree, true); err != nil {
		return ProjectRuntimeInstallReceipt{}, errors.Join(errProjectRuntime, err)
	}
	var expected ProjectRuntimeInstallReceipt
	if err := DecodeFile(filepath.Join(dir, projectRuntimeReceipt), &expected); err != nil {
		return ProjectRuntimeInstallReceipt{}, errors.Join(errProjectRuntime, err)
	}
	if expected.ProjectRuntimeInstallPlan != plan {
		return ProjectRuntimeInstallReceipt{}, errProjectRuntime
	}
	root, err := os.OpenRoot(tree)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	actual, err := p.measure(ctx, root, plan, false)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, errors.Join(errProjectRuntime, err)
	}
	if expected != actual {
		return ProjectRuntimeInstallReceipt{}, errProjectRuntime
	}
	return actual, nil
}

func (p ProjectRuntimeInstallProfile) measure(ctx context.Context, root *os.Root, plan ProjectRuntimeInstallPlan, stage bool) (ProjectRuntimeInstallReceipt, error) {
	info, err := root.Lstat(p.Binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0001 == 0 {
		return ProjectRuntimeInstallReceipt{}, errProjectRuntime
	}
	file, err := root.Open(p.Binary)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	if err := errors.Join(checkRuntimeELF(file, p.Arch), file.Close()); err != nil {
		return ProjectRuntimeInstallReceipt{}, errProjectRuntime
	}
	digest, executable, err := hashProjectRuntimeTree(ctx, root, p.Binary, stage)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	return ProjectRuntimeInstallReceipt{ProjectRuntimeInstallPlan: plan,
		RuntimeSHA256: executable, TreeSHA256: digest}, nil
}

func checkRuntimeELF(file io.Reader, arch string) error {
	var header [64]byte
	if _, err := io.ReadFull(file, header[:]); err != nil || string(header[:4]) != elf.ELFMAG ||
		header[4] != byte(elf.ELFCLASS64) || header[5] != byte(elf.ELFDATA2LSB) || header[6] != byte(elf.EV_CURRENT) ||
		elf.Machine(binary.LittleEndian.Uint16(header[18:20])) != runtimeELFMachine(arch) {
		return errProjectRuntime
	}
	kind := elf.Type(binary.LittleEndian.Uint16(header[16:18]))
	if kind != elf.ET_EXEC && kind != elf.ET_DYN {
		return errProjectRuntime
	}
	return nil
}
