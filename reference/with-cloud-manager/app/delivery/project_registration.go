package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type ProjectRegistrationTemplate struct {
	ReleaseProfile        string                `json:"release_profile"`
	DataRoot              string                `json:"data_root"`
	NamePrefix            string                `json:"name_prefix"`
	ArtifactIntake        ProjectArtifactIntake `json:"artifact_intake,omitzero"`
	ArtifactStore         string                `json:"artifact_store,omitempty"`
	MaxStopTimeoutSeconds int                   `json:"max_stop_timeout_seconds,omitempty"`
}

type ProjectRegistrationDraft struct {
	Name               string                `json:"name"`
	Version            string                `json:"version"`
	Limits             ProjectResourceLimits `json:"limits"`
	Upload             ProjectArtifactUpload `json:"upload,omitzero"`
	StopTimeoutSeconds int                   `json:"stop_timeout_seconds,omitempty"`
}

func (d ProjectRegistrationDraft) Valid() bool {
	return ValidNativeProjectName(d.Name) && versionPattern.MatchString(d.Version) && d.Limits.Valid() && validProjectStopTimeout(d.StopTimeoutSeconds) &&
		(d.Upload == (ProjectArtifactUpload{}) || d.Upload.Valid())
}

type ProjectRegistrationPolicy struct {
	NamePrefix            string                `json:"name_prefix"`
	Limits                ProjectResourceLimits `json:"limits"`
	ArtifactIntake        ProjectArtifactIntake `json:"artifact_intake,omitzero"`
	MaxStopTimeoutSeconds int                   `json:"max_stop_timeout_seconds,omitempty"`
}

func (p ProjectRegistrationPolicy) Valid() bool {
	prefix, suffix := strings.CutSuffix(p.NamePrefix, "-")
	return suffix && len(p.NamePrefix) <= 40 && ValidNativeProjectName(prefix) && p.Limits.Valid() && validProjectStopTimeout(p.MaxStopTimeoutSeconds) &&
		(p.ArtifactIntake == (ProjectArtifactIntake{}) || p.ArtifactIntake.Valid())
}

func (p ProjectRegistrationPolicy) Allows(d ProjectRegistrationDraft) bool {
	if !d.Valid() || !strings.HasPrefix(d.Name, p.NamePrefix) || !p.Limits.Allows(d.Limits) || d.StopTimeoutSeconds > p.MaxStopTimeoutSeconds {
		return false
	}
	if p.ArtifactIntake == (ProjectArtifactIntake{}) {
		return d.Upload == (ProjectArtifactUpload{})
	}
	return p.ArtifactIntake.Allows(d.Upload)
}

type ProjectRegistrationPreview struct {
	Source    ProjectReleaseDescriptor
	Policy    ProjectRegistrationPolicy
	Candidate ProjectReleaseDescriptor
	Baseline  string
	profile   ProjectReleaseProfile
	unit      ProjectUnit
}

func DescribeProjectRegistration(templatePath, registry string) (ProjectReleaseDescriptor, ProjectRegistrationPolicy, error) {
	source, policy, _, err := readProjectRegistration(templatePath, registry)
	return source, policy, err
}

func readProjectRegistration(templatePath, registry string) (ProjectReleaseDescriptor, ProjectRegistrationPolicy, ProjectRegistrationTemplate, error) {
	var template ProjectRegistrationTemplate
	if err := DecodeFile(templatePath, &template); err != nil {
		return ProjectReleaseDescriptor{}, ProjectRegistrationPolicy{}, template, err
	}
	if !validUnitPath(template.DataRoot) || !validUnitPath(template.ReleaseProfile) || !validUnitPath(registry) {
		return ProjectReleaseDescriptor{}, ProjectRegistrationPolicy{}, template, errProjectRelease
	}
	if err := privateDirectory(registry); err != nil {
		return ProjectReleaseDescriptor{}, ProjectRegistrationPolicy{}, template, err
	}
	info, err := os.Lstat(template.DataRoot)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return ProjectReleaseDescriptor{}, ProjectRegistrationPolicy{}, template, errors.Join(errProjectRelease, err)
	}
	source, err := DescribeProjectRelease(template.ReleaseProfile)
	policy := ProjectRegistrationPolicy{NamePrefix: template.NamePrefix, ArtifactIntake: template.ArtifactIntake,
		Limits: ProjectResourceLimits{MemoryMiB: source.MemoryMiB, CPUMilli: source.CPUMilli}, MaxStopTimeoutSeconds: template.MaxStopTimeoutSeconds}
	intake := policy.ArtifactIntake != (ProjectArtifactIntake{})
	if err != nil || !policy.Valid() || policy.MaxStopTimeoutSeconds > 0 && source.StopTimeoutSeconds > policy.MaxStopTimeoutSeconds || intake != (template.ArtifactStore != "") || intake && !validUnitPath(template.ArtifactStore) {
		return ProjectReleaseDescriptor{}, ProjectRegistrationPolicy{}, template, errors.Join(errProjectRelease, err)
	}
	// 目录与模板更改必须使旧的登记目标失效。
	description, err := json.Marshal(template)
	if err != nil {
		return ProjectReleaseDescriptor{}, ProjectRegistrationPolicy{}, template, err
	}
	source.Generation = sum([]byte(source.Generation + "\x00" + string(description) + "\x00" + registry))
	return source, policy, template, nil
}

func PreviewProjectRegistration(ctx context.Context, templatePath, registry string, draft ProjectRegistrationDraft, reader *WorkspaceReader) (ProjectRegistrationPreview, error) {
	source, policy, template, err := readProjectRegistration(templatePath, registry)
	if err != nil || !policy.Allows(draft) {
		return ProjectRegistrationPreview{}, errors.Join(ErrProjectReleaseIneligible, err)
	}
	var registered ProjectReleaseProfile
	if err := DecodeFile(template.ReleaseProfile, &registered); err != nil {
		return ProjectRegistrationPreview{}, err
	}
	// 登记模板只接受站点维护的发布描述。
	if registered.Configuration != nil {
		return ProjectRegistrationPreview{}, ErrProjectReleaseIneligible
	}
	var project NativeProject
	if err := DecodeFile(registered.ProjectProfile, &project); err != nil {
		return ProjectRegistrationPreview{}, err
	}
	project.Name, project.Version = draft.Name, draft.Version
	project.Data = filepath.Join(template.DataRoot, draft.Name)
	project.ExposeData = true
	project.MemoryMiB, project.CPUMilli = draft.Limits.MemoryMiB, draft.Limits.CPUMilli
	if draft.StopTimeoutSeconds != 0 {
		project.StopTimeoutSeconds = draft.StopTimeoutSeconds
	}
	dataIdentity := projectDataIdentity(project.Data)
	if dataIdentity == "" {
		return ProjectRegistrationPreview{}, ErrProjectReleaseIneligible
	}
	profile := ProjectReleaseProfile{Name: draft.Name, Version: draft.Version, Configuration: &project,
		HostSHA256: registered.HostSHA256, Systemctl: registered.Systemctl, SystemdAnalyze: registered.SystemdAnalyze,
		ReadinessURL: registered.ReadinessURL, VersionedReadiness: registered.VersionedReadiness,
		DataIdentity: dataIdentity, Journal: projectRegistrationJournal(registry, draft.Name)}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ProjectRegistrationPreview{}, err
	}
	uploaded := draft.Upload != (ProjectArtifactUpload{})
	var unit ProjectUnit
	if uploaded {
		if err := configureProjectArtifact(&project, template.ArtifactStore, draft.Upload, reader); err != nil {
			return ProjectRegistrationPreview{}, err
		}
		unit, err = inspectIntakeUnit(ctx, project, draft.Upload, reader)
	} else {
		unit, err = prepareProjectUnit(ctx, project)
	}
	if err != nil {
		return ProjectRegistrationPreview{}, err
	}
	candidate := nativeRelease{ProjectReleaseProfile: profile, boot: strings.TrimSpace(string(boot))}
	if err := candidate.bindProjectUnit(project, unit); err != nil {
		return ProjectRegistrationPreview{}, err
	}
	if !uploaded {
		if err := candidate.verify(ctx); err != nil {
			return ProjectRegistrationPreview{}, err
		}
	}
	baseline := sum([]byte(source.Generation + "\x00" + dataIdentity))
	return ProjectRegistrationPreview{Source: source, Policy: policy, Candidate: candidate.descriptor(),
		Baseline: baseline, profile: profile, unit: unit}, nil
}

func projectDataIdentity(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return ""
	}
	identity, _ := workspaceRangeStat(info)
	if identity == "" {
		return ""
	}
	return sum([]byte(identity))
}

func projectRegistrationJournal(registry, name string) string {
	return filepath.Join(registry, "journal-"+sum([]byte(name)))
}

func projectRegistrationName(name, version string) string {
	return "project-" + sum([]byte(name+"\x00"+version)) + ".json"
}

func RegisteredProjectProfiles(registry string) (_ []string, retErr error) {
	if registry == "" {
		return nil, nil
	}
	if err := privateDirectory(registry); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(registry)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	const maximumEntries = MaxProjectReleaseProfiles * 4
	entries, err := dir.ReadDir(maximumEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > maximumEntries {
		return nil, errors.Join(errProjectRelease, err)
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		digest, found := strings.CutPrefix(entry.Name(), "project-")
		key, hasSuffix := strings.CutSuffix(digest, ".json")
		if !found || !hasSuffix || !hexDigestPattern.MatchString(key) {
			continue
		}
		if !entry.Type().IsRegular() {
			return nil, errProjectRelease
		}
		path := filepath.Join(registry, entry.Name())
		raw, err := readSiteDestination(root, entry.Name())
		if errors.Is(err, os.ErrNotExist) {
			// 回收可在枚举后删除已归档的登记副本。
			continue
		}
		if err != nil || len(raw) > 64<<10 {
			return nil, errors.Join(errProjectRelease, err)
		}
		var profile ProjectReleaseProfile
		if err := decodeSiteJSON(raw, &profile); err != nil {
			return nil, err
		}
		if profile.Configuration == nil || !ValidNativeProjectName(profile.Name) || !versionPattern.MatchString(profile.Version) ||
			!hexDigestPattern.MatchString(profile.DataIdentity) || profile.Journal != projectRegistrationJournal(registry, profile.Name) ||
			entry.Name() != projectRegistrationName(profile.Name, profile.Version) {
			return nil, errProjectRelease
		}
		archive, err := readProjectRegistryArchive(root, profile.Name)
		switch {
		case err == nil:
			if err := verifyProjectArchiveShadow(archive, profile.Version, raw); err != nil {
				return nil, err
			}
			continue
		case !errors.Is(err, os.ErrNotExist) || errors.Is(err, errProjectRelease):
			return nil, err
		}
		if len(paths) == MaxProjectReleaseProfiles {
			return nil, errProjectRelease
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func ExecuteProjectRegistration(ctx context.Context, templatePath, registry string, draft ProjectRegistrationDraft,
	approved ProjectRegistrationPreview, staticProfiles []string, reader *WorkspaceReader, execute bool, authorize func(context.Context) error,
) (_ string, _ bool, retErr error) {
	if !draft.Valid() || !approved.Candidate.Valid() || approved.Candidate.Name != draft.Name || approved.Candidate.Version != draft.Version {
		return "", false, errProjectRelease
	}
	root, lock, err := lockDeliveryDirectory(ctx, registry, errProjectRelease)
	if err != nil {
		return "", false, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), root.Close()) }()
	name := projectRegistrationName(draft.Name, draft.Version)
	if _, err := root.Lstat(name); err == nil {
		if execute {
			return "", false, ErrProjectReleaseIneligible
		}
		installed, err := DescribeProjectRelease(filepath.Join(registry, name))
		if err != nil || installed.ArtifactSHA256 != approved.Candidate.ArtifactSHA256 ||
			installed.FragmentSHA256 != approved.Candidate.FragmentSHA256 {
			return "", false, errors.Join(ErrProjectReleaseIneligible, err)
		}
		if draft.Upload != (ProjectArtifactUpload{}) {
			native, err := loadProjectRelease(ctx, filepath.Join(registry, name))
			if err != nil || native.Configuration == nil || native.Configuration.ArtifactSHA != draft.Upload.SHA256 {
				return "", false, errors.Join(ErrProjectReleaseIneligible, err)
			}
		}
		return "registered", false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	if !execute {
		return "", false, nil
	}
	matches := func(preview ProjectRegistrationPreview) bool {
		return preview.Source == approved.Source && preview.Policy == approved.Policy &&
			preview.Candidate == approved.Candidate && preview.Baseline == approved.Baseline
	}
	preview, err := PreviewProjectRegistration(ctx, templatePath, registry, draft, reader)
	if err != nil || !matches(preview) || authorize == nil {
		return "", false, errors.Join(ErrProjectReleaseIneligible, err)
	}
	if err := CheckProjectRegistrationSlot(ctx, registry, staticProfiles, preview); err != nil {
		return "", false, err
	}
	if err := authorize(ctx); err != nil {
		return "", false, err
	}
	preview, err = PreviewProjectRegistration(ctx, templatePath, registry, draft, reader)
	if err != nil || !matches(preview) {
		return "", false, errors.Join(ErrProjectReleaseIneligible, err)
	}
	if err := CheckProjectRegistrationSlot(ctx, registry, staticProfiles, preview); err != nil {
		return "", false, err
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if draft.Upload != (ProjectArtifactUpload{}) {
		if err := installIntakeArtifact(ctx, *preview.profile.Configuration, draft.Upload, reader); err != nil {
			return "", false, restorePhase("project_artifact", err)
		}
		n := nativeRelease{ProjectReleaseProfile: preview.profile, unit: preview.unit}
		if err := n.verify(ctx); err != nil {
			return "", false, restorePhase("unit_validation", err)
		}
	}
	if err := root.Mkdir(filepath.Base(preview.profile.Journal), 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", false, err
	}
	if err := privateDirectory(preview.profile.Journal); err != nil {
		return "", false, err
	}
	body, err := json.Marshal(preview.profile)
	if err != nil {
		return "", false, err
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if err := publishSiteContent(root, name, body); err != nil {
		return "", true, err
	}
	actual, err := DescribeProjectRelease(filepath.Join(registry, name))
	if err != nil || actual != preview.Candidate {
		return "", true, errors.Join(errProjectRelease, err)
	}
	return "registered", true, nil
}

func CheckProjectRegistrationSlot(ctx context.Context, registry string, staticProfiles []string, preview ProjectRegistrationPreview) (retErr error) {
	paths, err := RegisteredProjectProfiles(registry)
	if err != nil || len(paths)+len(staticProfiles) >= MaxProjectReleaseProfiles || preview.profile.Configuration == nil {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	for _, path := range staticProfiles {
		var existing ProjectReleaseProfile
		if err := DecodeFile(path, &existing); err != nil {
			return err
		}
		if existing.Name == preview.Candidate.Name {
			return ErrProjectReleaseIneligible
		}
	}
	knownProject := false
	for _, path := range paths {
		var existing ProjectReleaseProfile
		if err := DecodeFile(path, &existing); err != nil {
			return err
		}
		if existing.Configuration == nil {
			return ErrProjectReleaseIneligible
		}
		if existing.Name == preview.Candidate.Name {
			knownProject = true
			if existing.Version == preview.Candidate.Version || existing.DataIdentity != preview.profile.DataIdentity ||
				existing.Configuration.User != preview.profile.Configuration.User {
				return ErrProjectReleaseIneligible
			}
		} else if existing.DataIdentity == preview.profile.DataIdentity {
			return ErrProjectReleaseIneligible
		}
	}
	if retired, err := ProjectRetired(preview.Candidate.Name); retired || err != nil {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	root, err := os.OpenRoot(registry)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if err := verifyRetainedProjectData(root, preview.Candidate.Name, preview.profile.DataIdentity); err != nil || knownProject {
		return err
	}
	service := siteService{ServiceProfile: ServiceProfile{
		Unit: "plumego-site-" + preview.Candidate.Name + ".service", Systemctl: preview.profile.Systemctl,
	}}
	out, err := service.command(ctx, "--property=LoadState", "--value", "show", "--", service.Unit).Output()
	if err != nil || strings.TrimSpace(string(out)) != "not-found" {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	return nil
}
