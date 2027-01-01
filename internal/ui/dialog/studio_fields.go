package dialog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Keep untouched values as raw JSON, including extension fields and exact numbers.
type studioLevel struct {
	parent []string
	index  int
	keys   []string
	values []json.RawMessage
	array  bool
}

func (e *studioEditor) breadcrumb() string {
	var labels []string
	for _, p := range e.path {
		labels = append(labels, p.parent[p.index])
	}
	return strings.Join(labels, " / ")
}

func (p studioLevel) summary(i int) string {
	v := bytes.TrimSpace(p.values[i])
	if len(v) == 0 {
		return ""
	}
	switch v[0] {
	case '[':
		return "→ list"
	case '{':
		var id struct{ ID, Name string }
		if json.Unmarshal(v, &id) == nil {
			if id.ID != "" {
				return "→ " + id.ID
			}
			if id.Name != "" {
				return "→ " + id.Name
			}
		}
		return "→ fields"
	}
	return string(v)
}

func (e *studioEditor) openLevel(raw string) bool {
	p := studioLevel{parent: e.rows, index: e.index}
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "[") {
		p.array = true
		if json.Unmarshal([]byte(raw), &p.values) != nil {
			return false
		}
		for i := range p.values {
			p.keys = append(p.keys, fmt.Sprintf("[%d]", i))
		}
	} else if strings.HasPrefix(raw, "{") {
		var object map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &object) != nil {
			return false
		}
		for key := range object {
			p.keys = append(p.keys, key)
		}
		slices.Sort(p.keys)
		for _, key := range p.keys {
			p.values = append(p.values, object[key])
		}
	}
	if len(p.keys) == 0 {
		return false
	}
	e.path = append(e.path, p)
	e.rows = p.keys
	e.index = 0
	return true
}

func (e *studioEditor) popLevel() {
	n := len(e.path) - 1
	p := e.path[n]
	e.rows, e.index = p.parent, p.index
	e.path = e.path[:n]
}

func (e *studioEditor) currentValue() (string, error) {
	if len(e.path) == 0 {
		return e.section(nil)
	}
	var out bytes.Buffer
	err := json.Indent(&out, e.path[len(e.path)-1].values[e.index], "", "  ")
	return out.String(), err
}

func (e *studioEditor) applyValue(value string) error {
	if len(e.path) == 0 {
		_, err := e.section(&value)
		return err
	}
	if !json.Valid([]byte(value)) {
		return fmt.Errorf("enter a JSON value; quote text strings")
	}
	updates := make([]json.RawMessage, len(e.path))
	raw := json.RawMessage(value)
	idx := e.index
	for i := len(e.path) - 1; i >= 0; i-- {
		p := e.path[i]
		updates[i] = raw
		values := slices.Clone(p.values)
		values[idx] = raw
		var obj any = values
		if !p.array {
			m := map[string]json.RawMessage{}
			for j, key := range p.keys {
				m[key] = values[j]
			}
			obj = m
		}
		data, err := json.MarshalIndent(obj, "", "  ")
		if err != nil {
			return err
		}
		raw = data
		idx = p.index
	}
	root := *e
	root.index = idx
	root.rows = e.path[0].parent
	encoded := string(raw)
	if _, err := root.section(&encoded); err != nil {
		return err
	}
	idx = e.index
	for i := len(e.path) - 1; i >= 0; i-- {
		e.path[i].values[idx] = updates[i]
		idx = e.path[i].index
	}
	return nil
}
