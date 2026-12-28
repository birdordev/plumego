package sharding

import (
	"errors"
	"testing"
)

func TestListStrategyOwnsMappings(t *testing.T) {
	input := map[any]int{"a": 1}
	l := NewListStrategy(input)
	delete(input, "a")
	if got, err := l.Shard("a", 2); err != nil || got != 1 {
		t.Fatalf("lost mapping %v: %v", got, err)
	}
	l = NewListStrategyWithDefault(nil, 0)
	l.AddMapping("k", 1)
	for _, key := range []any{[]byte("x"), struct{ V any }{[]int{1}}} {
		l.AddMapping(key, 1)
		l.RemoveMapping(key)
		if _, err := l.Shard(key, 2); !errors.Is(err, ErrInvalidShardKey) {
			t.Fatal(err)
		}
	}
	if got, err := l.Shard("k", 2); err != nil || got != 1 {
		t.Fatal("nil mapping was not initialized")
	}
}
