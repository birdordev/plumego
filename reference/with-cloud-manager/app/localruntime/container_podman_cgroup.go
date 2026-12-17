package localruntime

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const podmanCgroupRoot = "/sys/fs/cgroup"

func (p containerLifecycle) verifyPodmanCgroupMode(ctx context.Context, id string) error {
	if !validSHA(id) {
		return ErrConflict
	}
	var item struct {
		ID         string
		HostConfig struct{ Cgroups string }
	}
	if err := dockerGet(ctx, p.client, "http://docker", "/v4.0.0/libpod/containers/"+id+"/json", "", &item); err != nil {
		return err
	}
	if item.ID == id {
		switch item.HostConfig.Cgroups {
		case "default", "enabled", "no-conmon":
			return nil
		}
	}
	return ErrConflict
}

func (p containerLifecycle) verifyPodmanResourceControllers(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return ErrConflict
	}
	var info struct {
		Host struct {
			CgroupVersion     string
			CgroupControllers []string
		}
	}
	if err := dockerGet(ctx, p.client, "http://docker", "/v4.0.0/libpod/info", "", &info); err != nil {
		return err
	}
	controllers, err := os.ReadFile(podmanCgroupRoot + "/cgroup.controllers")
	if err != nil {
		return errors.Join(ErrConflict, err)
	}
	if info.Host.CgroupVersion != "v2" || !p.Limits.hasControllers(info.Host.CgroupControllers) ||
		!p.Limits.hasControllers(strings.Fields(string(controllers))) {
		return ErrConflict
	}
	return nil
}

func (l ContainerResourceLimits) hasControllers(names []string) bool {
	return (l.CPUMillis == 0 || slices.Contains(names, "cpu")) &&
		(l.MemoryMiB == 0 || slices.Contains(names, "memory"))
}

// 核验期间引擎、容器或进程代次变化时，不能把旧进程的配额归给当前实例。
func (p containerLifecycle) verifyLivePodmanLimits(ctx context.Context, state lifecycleContainerState, network string, hierarchy *PodmanHierarchyLimits) error {
	if err := verifyPodmanEffectiveLimits(ctx, state, p.Limits, hierarchy); err != nil {
		return err
	}
	latest, err := p.inspect(ctx, p.Container, network)
	if err != nil || latest != state {
		return errors.Join(ErrConflict, err)
	}
	return p.verifyEngine(ctx)
}

func verifyPodmanEffectiveLimits(ctx context.Context, state lifecycleContainerState, limits ContainerResourceLimits, hierarchy *PodmanHierarchyLimits) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if state.PID <= 0 || !validSHA(state.ID) {
		return ErrConflict
	}
	membership := "/proc/" + strconv.Itoa(state.PID) + "/cgroup"
	before, err := os.ReadFile(membership)
	if err != nil {
		return errors.Join(ErrConflict, err)
	}
	group, ok := podmanProcessCgroup(string(before), state.ID)
	if !ok {
		return ErrConflict
	}
	root, err := os.OpenRoot(podmanCgroupRoot)
	if err != nil {
		return errors.Join(ErrConflict, err)
	}
	observed, readErr := checkPodmanCgroupLimits(root.FS(), group, limits)
	if readErr == nil && hierarchy != nil {
		*hierarchy, readErr = podmanHierarchyLimits(ctx, root.FS(), group, observed)
	}
	closeErr := root.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return err
	}
	after, err := os.ReadFile(membership)
	if err != nil || !bytes.Equal(before, after) {
		return errors.Join(ErrConflict, err)
	}
	return ctx.Err()
}

func podmanProcessCgroup(membership, id string) (string, bool) {
	for line := range strings.SplitSeq(membership, "\n") {
		group, unified := strings.CutPrefix(line, "0::/")
		if !unified {
			continue
		}
		leaf := path.Base(group)
		if leaf == "container" {
			leaf = path.Base(path.Dir(group))
		}
		return group, fs.ValidPath(group) && (leaf == "libpod-"+id || leaf == "libpod-"+id+".scope")
	}
	return "", false
}

func checkPodmanCgroupLimits(cgroups fs.FS, group string, limits ContainerResourceLimits) (engineResourceLimits, error) {
	var observed engineResourceLimits
	if limits.CPUMillis != 0 {
		raw, err := fs.ReadFile(cgroups, path.Join(group, "cpu.max"))
		if err != nil {
			return engineResourceLimits{}, errors.Join(ErrConflict, err)
		}
		values := strings.Fields(string(raw))
		if len(values) != 2 {
			return engineResourceLimits{}, ErrConflict
		}
		quota, quotaErr := strconv.ParseInt(values[0], 10, 64)
		period, periodErr := strconv.ParseInt(values[1], 10, 64)
		if quotaErr != nil || periodErr != nil {
			return engineResourceLimits{}, errors.Join(ErrConflict, quotaErr, periodErr)
		}
		observed.CpuQuota, observed.CpuPeriod = quota, period
	}
	if limits.MemoryMiB != 0 {
		raw, err := fs.ReadFile(cgroups, path.Join(group, "memory.max"))
		if err != nil {
			return engineResourceLimits{}, errors.Join(ErrConflict, err)
		}
		memory, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil {
			return engineResourceLimits{}, errors.Join(ErrConflict, err)
		}
		observed.Memory = memory
	}
	if !limits.matchesEngine(observed) {
		return engineResourceLimits{}, ErrConflict
	}
	return observed, nil
}
