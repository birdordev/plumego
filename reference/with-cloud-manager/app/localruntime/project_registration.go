package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"with-cloud-manager/app/delivery"
)

const projectRegistrationAction = "register"
const maxProjectRegistrations = 8

type projectRegistrationManifest struct {
	Draft     delivery.ProjectRegistrationDraft `json:"draft"`
	Candidate delivery.ProjectReleaseDescriptor `json:"candidate"`
}

func (cfg collectorConfig) projectReleasePaths() ([]string, error) {
	registered, err := delivery.RegisteredProjectProfiles(cfg.ProjectRegistry)
	if err != nil {
		return nil, err
	}
	if len(registered)+len(cfg.ProjectReleases) > delivery.MaxProjectReleaseProfiles {
		return nil, errConfig
	}
	return slices.Concat(cfg.ProjectReleases, registered), nil
}

func describeProjectRegistration(path, registry string) (projectReleaseTarget, error) {
	source, policy, err := delivery.DescribeProjectRegistration(path, registry)
	return projectReleaseTarget{ProjectReleaseDescriptor: source, Action: projectRegistrationAction, Registration: policy}, err
}

func registrationIntent(target projectReleaseTarget, artifact, baseline string) string {
	return digest([]byte(target.Generation + "\x00" + artifact + "\x00" + baseline))
}

func (m projectReleaseManifest) validRegistration(p OperationPlan) bool {
	if m.Registration == nil || m.Edit != nil || m.PreviousState != "absent" || m.PreviousFragment != "" || m.PreviousStartup != "" {
		return false
	}
	draft, candidate := m.Registration.Draft, m.Registration.Candidate
	stopTimeout := draft.StopTimeoutSeconds
	if stopTimeout == 0 {
		stopTimeout = m.Target.StopTimeoutSeconds
	}
	return m.Target.Registration.Allows(draft) && candidate.Valid() &&
		draft.Name == p.Target && draft.Version == p.Version && candidate.Name == draft.Name && candidate.Version == draft.Version &&
		candidate.HostSHA256 == m.Target.HostSHA256 && candidate.Runtime == m.Target.Runtime &&
		candidate.ReadinessProbe == m.Target.ReadinessProbe && candidate.VersionedReadiness == m.Target.VersionedReadiness &&
		candidate.EditableLimits == (delivery.ProjectResourceLimits{}) &&
		candidate.MemoryMiB == draft.Limits.MemoryMiB && candidate.CPUMilli == draft.Limits.CPUMilli && candidate.StopTimeoutSeconds == stopTimeout &&
		candidate.ArtifactSHA256 == p.ArtifactSHA256 && m.IntentSHA == registrationIntent(m.Target, p.ArtifactSHA256, p.BaselineSHA256)
}

func prepareProjectRegistration(ctx context.Context, cfg collectorConfig, path string, target projectReleaseTarget, draft delivery.ProjectRegistrationDraft) (_ *OperationPlan, retErr error) {
	if path == "" || !target.valid() || !target.Registration.Allows(draft) {
		return nil, ErrConflict
	}
	reader, err := cfg.projectArtifactReader(draft.Upload)
	if err != nil {
		return nil, errors.Join(ErrConflict, err)
	}
	if reader != nil {
		defer func() { retErr = errors.Join(retErr, reader.Close()) }()
	}
	preview, err := delivery.PreviewProjectRegistration(ctx, path, cfg.ProjectRegistry, draft, reader)
	if err != nil || preview.Source != target.ProjectReleaseDescriptor || preview.Policy != target.Registration {
		return nil, errors.Join(ErrConflict, err)
	}
	if err := delivery.CheckProjectRegistrationSlot(ctx, cfg.ProjectRegistry, cfg.ProjectReleases, preview); err != nil {
		return nil, errors.Join(ErrConflict, err)
	}
	manifest := projectReleaseManifest{Target: target, PreviousState: "absent",
		IntentSHA:    registrationIntent(target, preview.Candidate.ArtifactSHA256, preview.Baseline),
		Registration: &projectRegistrationManifest{Draft: draft, Candidate: preview.Candidate}}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	plan := OperationPlan{Kind: projectReleaseKind, Target: draft.Name, Version: draft.Version, Action: projectRegistrationAction,
		ArtifactSHA256: preview.Candidate.ArtifactSHA256, BaselineSHA256: preview.Baseline, Manifest: string(raw)}
	plan.SHA256 = plan.projectReleaseFingerprint()
	if !plan.valid() {
		return nil, ErrConflict
	}
	return &plan, nil
}

func projectRegistrationOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (_ string, _ bool, retErr error) {
	plan := op.Plan
	m, valid := plan.projectReleaseManifest()
	if !valid || cfg.ProjectRegistry == "" {
		return "", false, operationError("plan", ErrInvalid)
	}
	var template string
	var reader *delivery.WorkspaceReader
	if execute {
		if gate == nil || !cfg.ProjectReleaseConsole {
			return "", false, operationError("authorization", ErrConflict)
		}
		var catalogErr error
		for _, path := range cfg.ProjectRegistrations {
			target, err := describeProjectRegistration(path, cfg.ProjectRegistry)
			catalogErr = errors.Join(catalogErr, err)
			if err == nil && target == m.Target {
				if template != "" {
					return "", false, operationError("profile", ErrConflict)
				}
				template = path
			}
		}
		if template == "" || catalogErr != nil {
			return "", false, operationError("profile", errors.Join(ErrConflict, catalogErr))
		}
		var err error
		reader, err = cfg.projectArtifactReader(m.Registration.Draft.Upload)
		if err != nil {
			return "", false, operationError("project_artifact", err)
		}
		if reader != nil {
			defer func() { retErr = errors.Join(retErr, reader.Close()) }()
			authorize := gate
			gate = func(ctx context.Context) error {
				if !isWorkspaceGeneration(reader, m.Registration.Draft.Upload.Generation) {
					return ErrConflict
				}
				return authorize(ctx)
			}
		}
	} else if op.WriteAuthorizedAt == nil {
		return "", false, nil
	}
	expected := delivery.ProjectRegistrationPreview{
		Source: m.Target.ProjectReleaseDescriptor, Policy: m.Target.Registration,
		Candidate: m.Registration.Candidate, Baseline: plan.BaselineSHA256,
	}
	return delivery.ExecuteProjectRegistration(ctx, template, cfg.ProjectRegistry, m.Registration.Draft, expected, cfg.ProjectReleases, reader, execute, gate)
}
