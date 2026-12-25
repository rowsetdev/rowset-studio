package api

import (
	"encoding/json"
	"sort"
	"strings"
)

// Annotations are extra fields a query response carries next to the result:
// its row backup, the node it ran on, what limited it.
type Annotations map[string]any

func (a Annotations) merge(other Annotations) Annotations {
	for key, value := range other {
		a[key] = value
	}
	return a
}

func (a Annotations) addTo(target map[string]any) map[string]any {
	for key, value := range a {
		target[key] = value
	}
	return target
}

// fields renders the annotations as leading JSON object members, each followed
// by a comma, in a stable order.
func (a Annotations) fields() string {
	keys := make([]string, 0, len(a))
	for key := range a {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var out strings.Builder
	for _, key := range keys {
		name, _ := json.Marshal(key)
		value, err := json.Marshal(a[key])
		if err != nil {
			continue
		}
		out.Write(name)
		out.WriteByte(':')
		out.Write(value)
		out.WriteByte(',')
	}
	return out.String()
}
