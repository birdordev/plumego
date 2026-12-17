package localruntime

import (
	"testing"
	"time"
)

func TestContainerLimitObservationScope(t *testing.T) {
	target := containerLifecycleTarget{Runtime: "podman", Generation: "v1", Limits: ContainerResourceLimits{MemoryMiB: 128}}
	zero := int64(0)
	h := &PodmanHierarchyLimits{MemoryBytes: &zero, MemoryConstrained: true}
	sample := target
	sample.Observation = &containerLimitObservation{State: "paused", ObservedAt: time.Now(), Hierarchy: h}
	if !sample.validObservation() {
		t.Fatal("应允许内存单项配置和零字节父级限制")
	}
	h.MemoryConstrained = false
	if sample.validObservation() {
		t.Fatal("收紧标记不一致")
	}
	h.MemoryConstrained = true
	h.CPUConstrained = true
	if sample.validObservation() {
		t.Fatal("不应上报未配置的 CPU 控制器")
	}
	h.CPUConstrained = false
	cache := containerLimitCache{samples: containerLifecycleTargets{"test": sample}}
	attached := func(v containerLifecycleTarget) bool {
		catalog := containerLifecycleTargets{"test": v}
		cache.attach(catalog)
		return catalog["test"].Observation != nil
	}
	if !attached(target) {
		t.Fatal("未关联快照")
	}
	changed := target
	changed.Generation = "v2"
	if attached(changed) {
		t.Fatal("沿用了上一代配置的样本")
	}
	changed = target
	changed.Limits.MemoryMiB = 256
	if attached(changed) || sample.matchesConfig(changed) {
		t.Fatal("不应忽略限额变化")
	}
	sample.Observation.ObservedAt = time.Now().Add(-2 * time.Minute)
	if attached(target) {
		t.Fatal("不应返回过期样本")
	}
	sample.Observation.ObservedAt = time.Now().Add(2 * time.Minute)
	if sample.validObservation() {
		t.Fatal("不应接受未来时间")
	}
}
