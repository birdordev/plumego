package localruntime

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// PodmanHierarchyLimits 记录可见层级中最严格的硬上限，不表示可独占的资源量。
type PodmanHierarchyLimits struct {
	CPUQuotaUS        int64  `json:"cpu_quota_us,omitempty"`
	CPUPeriodUS       int64  `json:"cpu_period_us,omitempty"`
	MemoryBytes       *int64 `json:"memory_bytes,omitempty"`
	CPUConstrained    bool   `json:"cpu_constrained"`
	MemoryConstrained bool   `json:"memory_constrained"`
}

// 叶节点已按批准配置核验。只查询声明的控制器，层级根没有对应的限制文件。
func podmanHierarchyLimits(ctx context.Context, groups fs.FS, group string, own engineResourceLimits) (PodmanHierarchyLimits, error) {
	if !fs.ValidPath(group) || group == "." {
		return PodmanHierarchyLimits{}, ErrConflict
	}

	result := PodmanHierarchyLimits{CPUQuotaUS: own.CpuQuota, CPUPeriodUS: own.CpuPeriod}
	if own.Memory > 0 {
		result.MemoryBytes = &own.Memory
	}
	for parent := path.Dir(group); parent != "."; parent = path.Dir(parent) {
		if err := ctx.Err(); err != nil {
			return PodmanHierarchyLimits{}, err
		}
		if own.CpuQuota != 0 {
			raw, err := fs.ReadFile(groups, path.Join(parent, "cpu.max"))
			if err != nil {
				return PodmanHierarchyLimits{}, errors.Join(ErrConflict, err)
			}
			if err := result.includeCPU(string(raw)); err != nil {
				return PodmanHierarchyLimits{}, err
			}
		}
		if own.Memory != 0 {
			raw, err := fs.ReadFile(groups, path.Join(parent, "memory.max"))
			if err != nil {
				return PodmanHierarchyLimits{}, errors.Join(ErrConflict, err)
			}
			value := strings.TrimSpace(string(raw))
			if value == "max" {
				continue
			}
			memory, err := strconv.ParseInt(value, 10, 64)
			if err != nil || memory < 0 {
				return PodmanHierarchyLimits{}, errors.Join(ErrConflict, err)
			}
			if memory < *result.MemoryBytes {
				result.MemoryBytes = &memory
				result.MemoryConstrained = true
			}
		}
	}
	return result, nil
}

func (l *PodmanHierarchyLimits) includeCPU(raw string) error {
	fields := strings.Fields(raw)
	if len(fields) != 2 {
		return ErrConflict
	}
	period, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || period <= 0 || period > 1_000_000 {
		return errors.Join(ErrConflict, err)
	}
	if fields[0] == "max" {
		return nil
	}
	quota, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || quota <= 0 {
		return errors.Join(ErrConflict, err)
	}
	// 叶节点配额和周期已核验。用整数除法比较严格上限，避免上级配额相乘溢出。
	if quota <= (l.CPUQuotaUS*period-1)/l.CPUPeriodUS {
		l.CPUQuotaUS, l.CPUPeriodUS = quota, period
		l.CPUConstrained = true
	}
	return nil
}
