package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// paramError marks local argument validation failures, which map to JSON-RPC
// -32602 rather than MCP isError tool results.
type paramError struct {
	msg string
}

func (e *paramError) Error() string {
	return e.msg
}

func paramErrorf(format string, args ...any) error {
	return &paramError{msg: fmt.Sprintf(format, args...)}
}

type argReader struct {
	args map[string]any
}

func newArgReader(spec *toolSpec, args map[string]any) (*argReader, error) {
	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !spec.allowed[key] {
			return nil, paramErrorf("unknown argument %q", key)
		}
	}
	return &argReader{args: args}, nil
}

func (a *argReader) requireString(name string) (string, error) {
	raw, ok := a.args[name]
	if !ok || raw == nil {
		return "", paramErrorf("missing required argument %q", name)
	}
	value, ok := raw.(string)
	if !ok {
		return "", paramErrorf("argument %q must be a string", name)
	}
	if strings.TrimSpace(value) == "" {
		return "", paramErrorf("argument %q must not be blank", name)
	}
	return value, nil
}

func (a *argReader) optionalString(name string) (string, bool, error) {
	raw, ok := a.args[name]
	if !ok || raw == nil {
		return "", false, nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", false, paramErrorf("argument %q must be a string", name)
	}
	return value, true, nil
}

func (a *argReader) requireInt(name string) (int, error) {
	raw, ok := a.args[name]
	if !ok {
		return 0, paramErrorf("missing required argument %q", name)
	}
	value, ok := parseJSONInt(raw)
	if !ok {
		return 0, paramErrorf("argument %q must be an integer", name)
	}
	return value, nil
}

func (a *argReader) optionalInt(name string) (int, bool, error) {
	raw, ok := a.args[name]
	if !ok {
		return 0, false, nil
	}
	value, ok := parseJSONInt(raw)
	if !ok {
		return 0, false, paramErrorf("argument %q must be an integer", name)
	}
	return value, true, nil
}

func parseJSONInt(raw any) (int, bool) {
	num, ok := raw.(json.Number)
	if !ok {
		return 0, false
	}
	value, err := strconv.Atoi(num.String())
	if err != nil {
		return 0, false
	}
	return value, true
}

func (a *argReader) optionalBool(name string) (bool, bool, error) {
	raw, ok := a.args[name]
	if !ok {
		return false, false, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, false, paramErrorf("argument %q must be a boolean", name)
	}
	return value, true, nil
}

func (a *argReader) requireStringArray(name string, minItems int) ([]string, error) {
	raw, ok := a.args[name]
	if !ok {
		return nil, paramErrorf("missing required argument %q", name)
	}
	return parseStringArray(name, raw, minItems)
}

func parseStringArray(name string, raw any, minItems int) ([]string, error) {
	items, ok := raw.([]any)
	if !ok {
		return nil, paramErrorf("argument %q must be an array of strings", name)
	}
	if len(items) < minItems {
		return nil, paramErrorf("argument %q must contain at least %d item(s)", name, minItems)
	}
	out := make([]string, len(items))
	for i, item := range items {
		value, ok := item.(string)
		if !ok {
			return nil, paramErrorf("argument %q[%d] must be a string", name, i)
		}
		if strings.TrimSpace(value) == "" {
			return nil, paramErrorf("argument %q[%d] must not be blank", name, i)
		}
		out[i] = value
	}
	return out, nil
}

func (a *argReader) optionalObject(name string) (map[string]any, bool, error) {
	raw, ok := a.args[name]
	if !ok {
		return nil, false, nil
	}
	value, ok := raw.(map[string]any)
	if !ok {
		return nil, false, paramErrorf("argument %q must be an object", name)
	}
	return value, true, nil
}

func (a *argReader) requireObject(name string) (map[string]any, error) {
	raw, ok := a.args[name]
	if !ok || raw == nil {
		return nil, paramErrorf("missing required argument %q", name)
	}
	value, ok := raw.(map[string]any)
	if !ok {
		return nil, paramErrorf("argument %q must be an object", name)
	}
	return value, nil
}

func (a *argReader) optionalLinks(name string) ([]map[string]any, bool, error) {
	raw, ok := a.args[name]
	if !ok {
		return nil, false, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, false, paramErrorf("argument %q must be an array of objects", name)
	}
	links := make([]map[string]any, len(items))
	allowed := map[string]bool{
		"to_kind":  true,
		"to_ref":   true,
		"relation": true,
		"evidence": true,
	}
	for i, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, false, paramErrorf("argument %q[%d] must be an object", name, i)
		}
		for key := range obj {
			if !allowed[key] {
				return nil, false, paramErrorf("argument %q[%d] has unknown field %q", name, i, key)
			}
		}
		link := make(map[string]any, len(allowed))
		for _, field := range []string{"to_kind", "to_ref", "relation", "evidence"} {
			value, exists := obj[field]
			if !exists {
				return nil, false, paramErrorf("argument %q[%d].%s is required", name, i, field)
			}
			str, ok := value.(string)
			if !ok {
				return nil, false, paramErrorf("argument %q[%d].%s must be a string", name, i, field)
			}
			if strings.TrimSpace(str) == "" {
				return nil, false, paramErrorf("argument %q[%d].%s must not be blank", name, i, field)
			}
			link[field] = str
		}
		links[i] = link
	}
	return links, true, nil
}

func requireEnum(name, value string, allowed ...string) error {
	for _, candidate := range allowed {
		if value == candidate {
			return nil
		}
	}
	return paramErrorf("argument %q must be one of %s", name, strings.Join(allowed, ", "))
}
