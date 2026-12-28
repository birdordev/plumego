package gateway

import (
	"sync"
	"testing"
)

type swappingBreaker struct {
	CircuitBreaker
	backend *Backend
}

func (b swappingBreaker) Call(fn func() error) error {
	b.backend.SetCircuitBreaker(nil)
	return fn()
}

func TestBackendBreakerHotSwap(t *testing.T) {
	b, err := NewBackend("http://localhost")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				b.SetCircuitBreaker(swappingBreaker{backend: b})
				b.HasCircuitBreaker()
				calls := 0
				if err := b.Execute(func() error { calls++; return nil }); err != nil || calls != 1 {
					t.Errorf("calls=%d err=%v", calls, err)
				}
			}
		})
	}
	wg.Wait()
}
