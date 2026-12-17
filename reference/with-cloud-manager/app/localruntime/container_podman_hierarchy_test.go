package localruntime

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"
)

func TestPodmanHierarchyLimits(t *testing.T) {
	t.Parallel()
	groups := fstest.MapFS{
		"user/cpu.max":            {Data: []byte("33333 100000")},
		"user/memory.max":         {Data: []byte("max")},
		"user/session/cpu.max":    {Data: []byte("10000 20000")},
		"user/session/memory.max": {Data: []byte("1234567")},
	}
	own := engineResourceLimits{CpuPeriod: 100000, CpuQuota: 50000, Memory: 64 << 20}
	read := func() (PodmanHierarchyLimits, error) {
		return podmanHierarchyLimits(t.Context(), groups, "user/session/id", own)
	}
	h, err := read()
	if err != nil || !h.CPUConstrained || !h.MemoryConstrained || h.CPUQuotaUS != 33333 || h.CPUPeriodUS != 100000 || h.MemoryBytes == nil || *h.MemoryBytes != 1234567 {
		t.Fatalf("多级限制不符 %+v %v", h, err)
	}
	groups["user/cpu.max"].Data = []byte("max 100000")
	groups["user/session/memory.max"].Data = []byte("0")
	h, err = read()
	if err != nil || h.CPUConstrained || h.CPUQuotaUS != 50000 || *h.MemoryBytes != 0 || !h.MemoryConstrained {
		t.Fatalf("等比周期或零值处理错误 %+v %v", h, err)
	}
	groups["user/session/cpu.max"].Data = []byte("9223372036854775807 10000")
	groups["user/session/memory.max"].Data = []byte("max")
	h, err = read()
	if err != nil || h.CPUConstrained || h.MemoryConstrained || *h.MemoryBytes != own.Memory {
		t.Fatalf("宽松限制导致溢出 %+v %v", h, err)
	}
	for _, raw := range []string{"max 0", "0 100000", "-1 1000", "max", "123 abc", "1 1000001"} {
		groups["user/cpu.max"].Data = []byte(raw)
		if _, err := read(); !errors.Is(err, ErrConflict) {
			t.Fatalf("接受异常 CPU 限制 %q", raw)
		}
	}
	own.CpuQuota, own.CpuPeriod = 0, 0
	if _, err := read(); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"-1", "bad", ""} {
		groups["user/memory.max"].Data = []byte(raw)
		if _, err := read(); !errors.Is(err, ErrConflict) {
			t.Fatalf("接受异常内存限制 %q", raw)
		}
	}
	delete(groups, "user/memory.max")
	if _, err := read(); !errors.Is(err, ErrConflict) {
		t.Fatal("缺失控制器应返回错误")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := podmanHierarchyLimits(ctx, groups, "user/id", own); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
