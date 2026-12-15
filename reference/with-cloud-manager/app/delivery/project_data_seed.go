package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const ProjectDataSeed = "seed-data"

// ProjectDataSeedSource 绑定已读回的隔离恢复操作。
type ProjectDataSeedSource struct {
	Operation string `json:"operation"`
	PlanSHA   string `json:"plan_sha256"`
	TreeSHA   string `json:"tree_sha256"`
}

func (s ProjectDataSeedSource) Valid() bool {
	return identifier(s.Operation) && hexDigestPattern.MatchString(s.PlanSHA) && hexDigestPattern.MatchString(s.TreeSHA)
}

// ProjectDataSeedPlan 绑定新的项目名称、已恢复的数据和目标模板。
type ProjectDataSeedPlan struct {
	Original  string                `json:"original"`
	HostSHA   string                `json:"host_sha256"`
	Project   string                `json:"project"`
	PolicySHA string                `json:"policy_sha256"`
	Source    ProjectDataSeedSource `json:"source"`
	SHA256    string                `json:"sha256"`
}

func (p ProjectDataSeedPlan) Valid() bool {
	fingerprint, err := p.fingerprint()
	return err == nil && ValidNativeProjectName(p.Original) && ValidNativeProjectName(p.Project) && p.Original != p.Project &&
		hexDigestPattern.MatchString(p.HostSHA) && hexDigestPattern.MatchString(p.PolicySHA) && p.Source.Valid() && p.SHA256 == fingerprint
}

func (p ProjectDataSeedPlan) fingerprint() (string, error) {
	p.SHA256 = ""
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return sum(raw), nil
}

// ProjectDataSeedSite 是站点预设的恢复源和登记模板。
type ProjectDataSeedSite struct {
	Registry, Repository, RestoreDirectory, Template string
	StaticProfiles                                   []string
}

type projectDataSeedDestination struct {
	root, prefix, systemctl, fingerprint, identity string
	uid, gid                                       int
}

func (s ProjectDataSeedSite) describe(ctx context.Context, original string) (ProjectReleaseDescriptor, projectDataSeedDestination, error) {
	source, _, restoreSHA, err := DescribeProjectDataRestore(ctx, s.Registry, s.Repository, s.RestoreDirectory, original)
	if err != nil {
		return source, projectDataSeedDestination{}, err
	}
	template, policy, profile, err := readProjectRegistration(s.Template, s.Registry)
	if err != nil || template.HostSHA256 != source.HostSHA256 || template.Runtime != source.Runtime ||
		policy.ArtifactIntake != (ProjectArtifactIntake{}) {
		return source, projectDataSeedDestination{}, errors.Join(ErrProjectReleaseIneligible, err)
	}
	if err := verifyNativeReclaimOwnedPath(profile.DataRoot); err != nil {
		return source, projectDataSeedDestination{}, err
	}
	if !disjointSnapshotLocations(profile.DataRoot, s.Registry) || !disjointSnapshotLocations(profile.DataRoot, s.RestoreDirectory) ||
		!disjointSnapshotLocations(profile.DataRoot, s.Repository) {
		return source, projectDataSeedDestination{}, ErrProjectReleaseIneligible
	}
	info, err := os.Lstat(profile.DataRoot)
	if err != nil {
		return source, projectDataSeedDestination{}, err
	}
	id, _ := workspaceRangeStat(info)
	if id == "" {
		return source, projectDataSeedDestination{}, ErrProjectReleaseIneligible
	}
	var release ProjectReleaseProfile
	if err := DecodeFile(profile.ReleaseProfile, &release); err != nil {
		return source, projectDataSeedDestination{}, err
	}
	var native NativeProject
	if err := DecodeFile(release.ProjectProfile, &native); err != nil {
		return source, projectDataSeedDestination{}, err
	}
	account, err := user.Lookup(native.User)
	if err != nil {
		return source, projectDataSeedDestination{}, err
	}
	uid, uidErr := strconv.Atoi(account.Uid)
	gid, gidErr := strconv.Atoi(account.Gid)
	if uidErr != nil || gidErr != nil || uid <= 0 || gid <= 0 {
		return source, projectDataSeedDestination{}, errors.Join(ErrProjectReleaseIneligible, uidErr, gidErr)
	}
	config, err := json.Marshal(profile)
	if err != nil {
		return source, projectDataSeedDestination{}, err
	}
	key := sum([]byte(strings.Join([]string{restoreSHA, template.HostSHA256, template.ArtifactSHA256, template.FragmentSHA256,
		sum(config), id, release.Systemctl, native.User, account.Uid, account.Gid}, "\x00")))
	return source, projectDataSeedDestination{root: profile.DataRoot, prefix: policy.NamePrefix, systemctl: release.Systemctl, fingerprint: key, identity: id, uid: uid, gid: gid}, nil
}

// Describe 返回可发布的恢复导入策略，仅公开站点校验摘要和名称前缀。
func (s ProjectDataSeedSite) Describe(ctx context.Context, original string) (ProjectReleaseDescriptor, string, string, error) {
	source, dest, err := s.describe(ctx, original)
	return source, dest.fingerprint, dest.prefix, err
}

func (d projectDataSeedDestination) open() (*os.Root, error) {
	root, err := os.OpenRoot(d.root)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	id, _ := workspaceRangeStat(info)
	if id != d.identity || !lnmpRootOwned(info) || info.Mode().Perm()&0022 != 0 {
		return nil, errors.Join(ErrProjectReleaseIneligible, root.Close())
	}
	return root, nil
}

func (s ProjectDataSeedSite) checkNewProject(ctx context.Context, registry, root *os.Root, dest projectDataSeedDestination, project string) error {
	if !ValidNativeProjectName(project) || !strings.HasPrefix(project, dest.prefix) {
		return ErrProjectReleaseIneligible
	}
	if _, err := root.Lstat(project); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	if _, err := readProjectRegistryArchive(registry, project); !errors.Is(err, os.ErrNotExist) || errors.Is(err, errProjectRelease) {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	if retired, err := ProjectRetired(project); retired || err != nil {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	paths, err := RegisteredProjectProfiles(s.Registry)
	if err != nil {
		return err
	}
	if len(paths)+len(s.StaticProfiles) >= MaxProjectReleaseProfiles {
		return ErrProjectReleaseIneligible
	}
	for _, path := range slices.Concat(paths, s.StaticProfiles) {
		var profile ProjectReleaseProfile
		if err := DecodeFile(path, &profile); err != nil {
			return err
		}
		if profile.Name == project {
			return ErrProjectReleaseIneligible
		}
	}
	service := siteService{ServiceProfile: ServiceProfile{Unit: "plumego-site-" + project + ".service", Systemctl: dest.systemctl}}
	status, err := service.command(ctx, "--property=LoadState", "--value", "show", "--", service.Unit).Output()
	if err != nil || strings.TrimSpace(string(status)) != "not-found" {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	return nil
}

func (s ProjectDataSeedSite) openSeedSource(ctx context.Context, source ProjectDataSeedSource, verifyTree bool) (_ *os.Root, retErr error) {
	bundle := filepath.Join(s.RestoreDirectory, ProjectDataRestoreBundle(source.Operation))
	if err := verifyNativeReclaimOwnedPath(bundle); err != nil {
		return nil, err
	}
	if err := privateDirectory(bundle); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(bundle)
	if err != nil {
		return nil, err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, root.Close())
		}
	}()
	raw, err := readSiteDestination(root, projectDataRestoreRecord)
	if err != nil {
		return nil, err
	}
	var proof ProjectDataRestoreEvidence
	if err := decodeSiteJSON(raw, &proof); err != nil || proof.OperationID != source.Operation ||
		proof.PlanSHA != source.PlanSHA || proof.TreeSHA != source.TreeSHA || proof.Bundle != ProjectDataRestoreBundle(source.Operation) {
		return nil, errors.Join(ErrProjectReleaseIneligible, err)
	}
	if verifyTree {
		tree, err := projectRestoreTree(ctx, root, false)
		if err != nil || tree != source.TreeSHA {
			return nil, errors.Join(ErrProjectReleaseIneligible, err)
		}
	}
	return root, nil
}

// Plan 预检已恢复数据和全新的项目名称。
func (s ProjectDataSeedSite) Plan(ctx context.Context, original, project string, ref ProjectDataSeedSource) (_ ProjectDataSeedPlan, retErr error) {
	var plan ProjectDataSeedPlan
	if !ValidNativeProjectName(original) || !ValidNativeProjectName(project) || original == project || !ref.Valid() {
		return plan, ErrProjectReleaseIneligible
	}
	source, dest, err := s.describe(ctx, original)
	if err != nil {
		return plan, err
	}
	registry, err := os.OpenRoot(s.Registry)
	if err != nil {
		return plan, err
	}
	defer func() { retErr = errors.Join(retErr, registry.Close()) }()
	parent, err := dest.open()
	if err != nil {
		return plan, err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	if err := s.checkNewProject(ctx, registry, parent, dest, project); err != nil {
		return plan, err
	}
	bundle, err := s.openSeedSource(ctx, ref, true)
	if err != nil {
		return plan, err
	}
	if err := bundle.Close(); err != nil {
		return plan, err
	}
	plan = ProjectDataSeedPlan{Original: original, HostSHA: source.HostSHA256, Project: project, PolicySHA: dest.fingerprint, Source: ref}
	plan.SHA256, err = plan.fingerprint()
	return plan, err
}
