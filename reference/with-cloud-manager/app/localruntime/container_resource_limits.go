package localruntime

import "context"

// ContainerResourceLimits 保存经审批的容器 CPU 和内存上限。
type ContainerResourceLimits struct {
	CPUMillis int `json:"cpu_millis,omitempty"`
	MemoryMiB int `json:"memory_mib,omitempty"`
}

func (l ContainerResourceLimits) validFor(runtime string) bool {
	if l == (ContainerResourceLimits{}) {
		return true
	}
	if runtime != "docker" && runtime != "podman" {
		return false
	}
	return (l.CPUMillis == 0 || l.CPUMillis >= 100 && l.CPUMillis <= 32000) &&
		(l.MemoryMiB == 0 || l.MemoryMiB >= 64 && l.MemoryMiB <= 65536)
}

type engineResourceLimits struct {
	NanoCpus  int64 `json:",omitempty"`
	CpuQuota  int64 `json:",omitempty"`
	CpuPeriod int64 `json:",omitempty"`
	Memory    int64 `json:",omitempty"`
}

func (l ContainerResourceLimits) engineLimits() engineResourceLimits {
	limits := engineResourceLimits{Memory: int64(l.MemoryMiB) << 20}
	if l.CPUMillis > 0 {
		limits.CpuPeriod = 100_000
		limits.CpuQuota = int64(l.CPUMillis) * 100
	}
	return limits
}

func (l ContainerResourceLimits) matchesEngine(limits engineResourceLimits) bool {
	if l.MemoryMiB != 0 && limits.Memory != int64(l.MemoryMiB)<<20 {
		return false
	}
	if l.CPUMillis == 0 {
		return true
	}
	if limits.NanoCpus != 0 {
		return limits.NanoCpus == int64(l.CPUMillis)*1_000_000
	}
	return limits.CpuPeriod > 0 && limits.CpuPeriod <= 1_000_000 &&
		limits.CpuQuota > 0 && limits.CpuQuota <= 32_000_000 &&
		limits.CpuQuota*1000 == limits.CpuPeriod*int64(l.CPUMillis)
}

func (p containerLifecycle) verifyResourceControllers(ctx context.Context) error {
	if p.Limits == (ContainerResourceLimits{}) {
		return nil
	}
	info, err := readEngineInfo(ctx, p.client, "http://docker")
	if err != nil {
		return err
	}
	if info.Kiri != nil {
		if info.ID != p.EngineID || !info.Kiri.LimitsProbed || info.Kiri.Stopped || info.Kiri.ReadOnly {
			return ErrConflict
		}
		return nil
	}
	if p.Limits.CPUMillis > 0 && (!info.CPUCfsPeriod || !info.CPUCfsQuota) ||
		p.Limits.MemoryMiB > 0 && !info.MemoryLimit {
		return ErrConflict
	}
	return nil
}
