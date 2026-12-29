package domain

import (
	"maps"
	"reflect"
	"slices"
)

// Clone isolates mutable account configuration, labels, bucket cooldowns, and capability sets.
func (a Account) Clone() Account {
	a.Labels = maps.Clone(a.Labels)
	a.BucketCooldowns = maps.Clone(a.BucketCooldowns)
	a.CoolingDownUntil = maps.Clone(a.CoolingDownUntil)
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

// Clone returns a copy of r with independent RecentIDs and Extras slices/maps.
func (r WatchRule) Clone() WatchRule {
	out := r
	if len(r.RecentIDs) > 0 {
		out.RecentIDs = slices.Clone(r.RecentIDs)
	}
	out.Extras = r.Extras.Clone()
	return out
}

// Clone returns a copy of d with independent Media, Cover, Tags, and Extras.
func (d ContentDraft) Clone() ContentDraft {
	out := d
	if len(d.Media) > 0 {
		out.Media = make([]MediaRef, len(d.Media))
		for i, m := range d.Media {
			out.Media[i] = m.Clone()
		}
	}
	if d.Cover != nil {
		c := d.Cover.Clone()
		out.Cover = &c
	}
	if d.ReplyTo != nil {
		rt := *d.ReplyTo
		out.ReplyTo = &rt
	}
	if len(d.Tags) > 0 {
		out.Tags = slices.Clone(d.Tags)
	}
	out.Extras = d.Extras.Clone()
	return out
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
