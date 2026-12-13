package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

var ErrProjectRuntimeIneligible = errors.New("native project runtime target does not match the registered release")

type ProjectRuntimeInstallPreview struct {
	Intent        ProjectRuntimeInstallPlan `json:"intent"`
	PreviousState string                    `json:"previous_state"`
}

func (p ProjectRuntimeInstallPreview) Valid() bool {
	return p.Intent.Valid() && (p.PreviousState == "absent" || p.PreviousState == "installed")
}

func DescribeProjectRuntimeInstall(profile string) (ProjectRuntimeInstallPlan, error) {
	_, plan, err := loadProjectRuntimePlan(profile)
	return plan, err
}

// PreviewProjectRuntimeInstall 在站点核验制品或现有安装，不创建目录或暂存文件。
func PreviewProjectRuntimeInstall(ctx context.Context, profile string) (ProjectRuntimeInstallPreview, error) {
	p, plan, err := loadProjectRuntimePlan(profile)
	if err != nil {
		return ProjectRuntimeInstallPreview{}, err
	}
	parent, err := os.Lstat(filepath.Join(p.Root, p.Kind))
	if err == nil && (!parent.IsDir() || !lnmpRootOwned(parent) || parent.Mode().Perm() != 0755) {
		return ProjectRuntimeInstallPreview{}, ErrProjectRuntimeIneligible
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ProjectRuntimeInstallPreview{}, err
	}
	target := filepath.Join(p.Kind, p.Version)
	_, err = os.Lstat(filepath.Join(p.Root, target))
	switch {
	case err == nil:
		if _, err := p.installed(ctx, target, plan); err != nil {
			if errors.Is(err, errProjectRuntime) && ctx.Err() == nil {
				err = errors.Join(ErrProjectRuntimeIneligible, err)
			}
			return ProjectRuntimeInstallPreview{}, err
		}
		return ProjectRuntimeInstallPreview{Intent: plan, PreviousState: "installed"}, nil
	case errors.Is(err, os.ErrNotExist):
		if err := p.verifyArchive(ctx); err != nil {
			return ProjectRuntimeInstallPreview{}, err
		}
		return ProjectRuntimeInstallPreview{Intent: plan, PreviousState: "absent"}, nil
	default:
		return ProjectRuntimeInstallPreview{}, err
	}
}

func ExecuteProjectRuntimeInstallFromPreview(ctx context.Context, profile string, preview ProjectRuntimeInstallPreview, execute bool, authorize func(context.Context) error) (ProjectRuntimeInstallReceipt, bool, error) {
	if !preview.Valid() {
		return ProjectRuntimeInstallReceipt{}, false, ErrProjectRuntimeIneligible
	}
	return executeProjectRuntimeInstall(ctx, profile, preview.Intent.PlanSHA256, execute, preview.PreviousState == "installed", authorize)
}
