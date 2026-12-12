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
)

const (
	projectRuntimeMaxArchive = 1 << 30
	projectRuntimeMaxTree    = 2 << 30
	projectRuntimeMaxEntries = 100000
	projectRuntimeReceipt    = "receipt.json"
)

var errProjectRuntime = errors.New("cannot verify native project runtime installation")

type projectRuntimeProfile struct {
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
	archive, size, err := p.openArchive()
	if err != nil {
		return ProjectRuntimeInstallPlan{}, err
	}
	if err := errors.Join(verifySnapshot(ctx, archive, SnapshotManifest{Bytes: size, SHA256: p.ArchiveSHA}), archive.Close()); err != nil {
		return ProjectRuntimeInstallPlan{}, err
	}
	return plan, nil
}

func InstallProjectRuntime(ctx context.Context, profile, approvedSHA string) (ProjectRuntimeInstallReceipt, error) {
	p, plan, err := loadProjectRuntimePlan(profile)
	if err != nil || plan.PlanSHA256 != approvedSHA {
		return ProjectRuntimeInstallReceipt{}, errProjectRuntime
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	defer func() { _ = root.Close() }()
	lock, err := root.Open(".")
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	defer func() { _ = lock.Close() }()
	if err := waitForDeliveryLock(ctx, lock); err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	return p.install(ctx, root, plan)
}

func loadProjectRuntimePlan(profile string) (projectRuntimeProfile, ProjectRuntimeInstallPlan, error) {
	var p projectRuntimeProfile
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
	data, err := json.Marshal(plan)
	if err != nil {
		return p, ProjectRuntimeInstallPlan{}, err
	}
	plan.PlanSHA256 = sum(append([]byte("plumego-project-runtime-install-v1\x00"), data...))
	return p, plan, nil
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

func (p projectRuntimeProfile) openArchive() (*os.File, int64, error) {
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

func (p projectRuntimeProfile) install(ctx context.Context, root *os.Root, plan ProjectRuntimeInstallPlan) (_ ProjectRuntimeInstallReceipt, resultErr error) {
	if err := root.Mkdir(p.Kind, 0755); err == nil {
		if err := errors.Join(root.Chmod(p.Kind, 0755), syncDeliveryDirectory(p.Root)); err != nil {
			return ProjectRuntimeInstallReceipt{}, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return ProjectRuntimeInstallReceipt{}, err
	}
	info, err := root.Lstat(p.Kind)
	if err != nil || !info.IsDir() || !lnmpRootOwned(info) || info.Mode().Perm() != 0755 {
		return ProjectRuntimeInstallReceipt{}, errProjectRuntime
	}
	target := filepath.Join(p.Kind, p.Version)
	if _, err := root.Lstat(target); err == nil {
		return p.installed(ctx, target, plan)
	} else if !errors.Is(err, os.ErrNotExist) {
		return ProjectRuntimeInstallReceipt{}, err
	}
	stage, err := os.MkdirTemp(filepath.Join(p.Root, p.Kind), ".runtime-")
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	staged := filepath.Join(p.Kind, filepath.Base(stage))
	defer func() {
		if staged != "" {
			resultErr = errors.Join(resultErr, root.RemoveAll(staged))
		}
	}()
	receipt, err := p.stage(ctx, stage, plan)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	if err := root.Rename(staged, target); err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	staged = ""
	return receipt, syncDeliveryDirectory(filepath.Dir(stage))
}

func (p projectRuntimeProfile) stage(ctx context.Context, dir string, plan ProjectRuntimeInstallPlan) (ProjectRuntimeInstallReceipt, error) {
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.Mkdir(runtimeDir, 0755); err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	root, err := os.OpenRoot(runtimeDir)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	defer func() { _ = root.Close() }()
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

func (p projectRuntimeProfile) installed(ctx context.Context, target string, plan ProjectRuntimeInstallPlan) (ProjectRuntimeInstallReceipt, error) {
	dir := filepath.Join(p.Root, target)
	tree := filepath.Join(dir, "runtime")
	if checkRuntimePathOwnership(tree, true) != nil {
		return ProjectRuntimeInstallReceipt{}, errProjectRuntime
	}
	var expected ProjectRuntimeInstallReceipt
	if DecodeFile(filepath.Join(dir, projectRuntimeReceipt), &expected) != nil || expected.ProjectRuntimeInstallPlan != plan {
		return ProjectRuntimeInstallReceipt{}, errProjectRuntime
	}
	root, err := os.OpenRoot(tree)
	if err != nil {
		return ProjectRuntimeInstallReceipt{}, err
	}
	defer func() { _ = root.Close() }()
	actual, err := p.measure(ctx, root, plan, false)
	if err != nil || expected != actual {
		return ProjectRuntimeInstallReceipt{}, errProjectRuntime
	}
	return actual, errors.Join(syncDeliveryDirectory(dir), syncDeliveryDirectory(filepath.Dir(dir)))
}

func (p projectRuntimeProfile) measure(ctx context.Context, root *os.Root, plan ProjectRuntimeInstallPlan, stage bool) (ProjectRuntimeInstallReceipt, error) {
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
