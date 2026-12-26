package pubsub

import (
	"maps"
	"reflect"
	"slices"
)

// maxCloneDepth is the maximum recursion depth for cloneValue.
// Structs or pointer chains deeper than this limit are returned as-is (shallow
// copy) to prevent stack overflows on cyclic or deeply-nested data.
const maxCloneDepth = 32

// Cloner is an interface for types that can clone themselves.
type Cloner interface {
	Clone() any
}

// DeepCopier is an interface for types that can deep copy themselves.
type DeepCopier interface {
	DeepCopy() any
}

// cloneMessage creates a defensive copy of a message.
func cloneMessage(msg Message) Message {
	if msg.Meta != nil {
		meta := make(map[string]string, len(msg.Meta))
		for k, v := range msg.Meta {
			meta[k] = v
		}
		msg.Meta = meta
	}
	msg.Data = cloneData(msg.Data)
	return msg
}

// cloneData creates a deep copy of the data payload.
// It uses fast paths for common types before falling back to reflection.
func cloneData(data any) any { return clonePayload(data, 0) }

func clonePayload(data any, depth int) any {
	if depth >= maxCloneDepth {
		return data
	}
	if data == nil {
		return nil
	}

	// Fast path: check interfaces first
	if copier, ok := data.(DeepCopier); ok {
		return copier.DeepCopy()
	}
	if copier, ok := data.(Cloner); ok {
		return copier.Clone()
	}

	// Fast path: common immutable types (no copy needed)
	switch data.(type) {
	case string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64, complex64, complex128:
		return data
	}

	switch v := data.(type) {
	case []byte:
		return copyPayloadSlice(v)
	case []string:
		return copyPayloadSlice(v)
	case []int:
		return copyPayloadSlice(v)
	case []int64:
		return copyPayloadSlice(v)
	case []float64:
		return copyPayloadSlice(v)
	case []any:
		if v == nil {
			return nil
		}
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = clonePayload(item, depth+1)
		}
		return out
	default:
		return clonePayloadMap(data, depth)
	}
}

func copyPayloadSlice[T any](in []T) any {
	if in == nil {
		return nil
	}
	return slices.Clone(in)
}

func copyPayloadMap[K comparable, V any](in map[K]V) any {
	if in == nil {
		return nil
	}
	return maps.Clone(in)
}

func copyNestedMap[K comparable](in map[K]any, depth int) any {
	if in == nil {
		return nil
	}
	out := make(map[K]any, len(in))
	for key, item := range in {
		out[key] = clonePayload(item, depth+1)
	}
	return out
}

func clonePayloadMap(data any, depth int) any {
	switch v := data.(type) {
	case map[string]any:
		return copyNestedMap(v, depth)
	case map[int]any:
		return copyNestedMap(v, depth)
	case map[string]string:
		return copyPayloadMap(v)
	case map[string]int:
		return copyPayloadMap(v)
	case map[string]int64:
		return copyPayloadMap(v)
	case map[string]float64:
		return copyPayloadMap(v)
	case map[string]bool:
		return copyPayloadMap(v)
	case map[int]string:
		return copyPayloadMap(v)
	default:
		return cloneValue(reflect.ValueOf(data), depth).Interface()
	}
}

// cloneValue preserves the input type, including named pointer types.
// Map keys retain their identity. Unexported struct fields remain zero.
func cloneValue(v reflect.Value, depth int) reflect.Value {
	if !v.IsValid() || depth >= maxCloneDepth {
		return v
	}
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer, reflect.Map, reflect.Slice:
		if v.IsNil() {
			return v
		}
	}
	switch v.Kind() {
	case reflect.Interface:
		out := reflect.New(v.Type()).Elem()
		out.Set(cloneValue(v.Elem(), depth+1))
		return out
	case reflect.Pointer:
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(cloneValue(v.Elem(), depth+1))
		return out.Convert(v.Type())
	case reflect.Map:
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), cloneValue(iter.Value(), depth+1))
		}
		return out
	case reflect.Slice, reflect.Array:
		return cloneSequence(v, depth)
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		for i := range v.NumField() {
			if out.Field(i).CanSet() {
				out.Field(i).Set(cloneValue(v.Field(i), depth+1))
			}
		}
		return out
	default:
		return v
	}
}

func cloneSequence(v reflect.Value, depth int) reflect.Value {
	var out reflect.Value
	if v.Kind() == reflect.Array {
		out = reflect.New(v.Type()).Elem()
	} else {
		out = reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		if v.Type().Elem().Kind() == reflect.Uint8 {
			reflect.Copy(out, v)
			return out
		}
	}
	for i := range v.Len() {
		out.Index(i).Set(cloneValue(v.Index(i), depth+1))
	}
	return out
}
