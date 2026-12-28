package domain

import (
	"maps"
	"reflect"
)

// Clone isolates mutable account configuration, labels and capability sets.
// Configuration and extras are JSON-like maps and slices. Opaque values such
// as handles supplied by the host retain their identity.
func (a Account) Clone() Account {
	a.Labels = maps.Clone(a.Labels)
	if a.Config != nil {
		a.Config = cloneContainers(a.Config).(map[string]any)
	}
	a.Extras = a.Extras.Clone()
	if a.Capabilities != nil {
		report := a.Capabilities.Clone()
		a.Capabilities = &report
	}
	return a
}

// Preserve typed collections (including []byte and []string), shared children
// and cycles without a lossy JSON round trip.
type containerID struct {
	typ    reflect.Type
	ptr    uintptr
	length int
}

func cloneContainers(v any) any {
	return copyContainer(reflect.ValueOf(v), make(map[containerID]reflect.Value)).Interface()
}
func copyContainer(v reflect.Value, seen map[containerID]reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		return copyContainer(v.Elem(), seen)
	case reflect.Map, reflect.Slice:
		if v.IsNil() {
			return v
		}
	default:
		return v
	}
	id := containerID{v.Type(), v.Pointer(), v.Len()}
	if prior, ok := seen[id]; ok {
		return prior
	}
	if v.Kind() == reflect.Map {
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		seen[id] = out
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), copyContainer(iter.Value(), seen))
		}
		return out
	}
	out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
	seen[id] = out
	switch v.Type().Elem().Kind() {
	case reflect.Map, reflect.Slice, reflect.Interface:
		for i := range v.Len() {
			out.Index(i).Set(copyContainer(v.Index(i), seen))
		}
	default:
		reflect.Copy(out, v)
	}
	return out
}
