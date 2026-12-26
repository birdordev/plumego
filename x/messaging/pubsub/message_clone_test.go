package pubsub

import "testing"

func TestCloneNestedPayloadOwnership(t *testing.T) {
	type pointer *int
	type nested struct {
		Values [1]map[int]pointer
		Bytes  []byte
	}
	n := 3
	value := nested{Values: [1]map[int]pointer{{1: &n}}, Bytes: []byte("ok")}
	input := map[string]any{"items": []any{map[int]any{1: value}}}
	copy := cloneData(input).(map[string]any)
	item := copy["items"].([]any)[0].(map[int]any)[1].(nested)
	*item.Values[0][1] = 9
	item.Bytes[0] = 'x'
	if n != 3 || string(value.Bytes) != "ok" {
		t.Fatal("clone mutated source")
	}
	if cloneData(pointer(&n)).(pointer) == &n {
		t.Fatal("shared named pointer")
	}
	if cloneData([]byte(nil)) != nil || cloneData(map[int]string(nil)) != nil {
		t.Fatal("nil container changed")
	}
}

func TestClonePayloadDepthBoundary(t *testing.T) {
	cycle := map[string]any{}
	cycle["next"] = cycle
	cursor := cloneData(cycle).(map[string]any)
	for i := range maxCloneDepth {
		cursor["level"] = i
		if _, shared := cycle["level"]; shared {
			t.Fatalf("shared payload at depth %d", i)
		}
		cursor = cursor["next"].(map[string]any)
	}
	cursor["level"] = maxCloneDepth
	if cycle["level"] != maxCloneDepth {
		t.Fatal("expected shallow copy at depth limit")
	}
}
