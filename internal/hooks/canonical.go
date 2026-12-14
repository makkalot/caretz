package hooks

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// CanonicalArguments rewrites a tool call's argument keys to the exact
// property names in schema, the tool's JSON schema, recursing into nested
// objects and array items.
//
// Tools decode arguments with encoding/json, which matches keys without
// regard to case (Unicode simple folding, as strings.EqualFold does), while
// rules and hooks read keys exactly. Without this, {"Command": "git push"}
// would run as a command yet never match Bash(git push *). Two keys that
// fold to the same property are refused: the decoder would keep the last
// one, so rules could see a different value than the one that runs.
// Keys the schema doesn't declare are kept as they are. Arguments that
// aren't a JSON object are returned unchanged for the tool to reject.
func CanonicalArguments(arguments string, schema map[string]any) (string, error) {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" || schema == nil {
		return arguments, nil
	}
	var value any
	if err := json.Unmarshal([]byte(trimmed), &value); err != nil {
		return arguments, nil
	}
	if _, ok := value.(map[string]any); !ok {
		return arguments, nil
	}
	changed, err := canonicalValue(value, schema, "")
	if err != nil || !changed {
		return arguments, err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return arguments, fmt.Errorf("encode canonical arguments: %w", err)
	}
	return string(data), nil
}

// canonicalValue rewrites value in place to match schema and reports
// whether anything changed. at names the value in errors.
func canonicalValue(value any, schema map[string]any, at string) (bool, error) {
	switch v := value.(type) {
	case map[string]any:
		properties, _ := schema["properties"].(map[string]any)
		if len(properties) == 0 {
			return false, nil
		}
		return canonicalObject(v, properties, at)
	case []any:
		items, _ := schema["items"].(map[string]any)
		if items == nil {
			return false, nil
		}
		changed := false
		for i, item := range v {
			itemChanged, err := canonicalValue(item, items, fmt.Sprintf("%s[%d].", strings.TrimSuffix(at, "."), i))
			if err != nil {
				return false, err
			}
			changed = changed || itemChanged
		}
		return changed, nil
	}
	return false, nil
}

func canonicalObject(object map[string]any, properties map[string]any, at string) (bool, error) {
	changed := false
	// Which sent key claimed each property, to catch two that fold together.
	claimed := map[string]string{}
	for _, key := range sortedKeys(object) {
		name, ok := propertyName(properties, key)
		if !ok {
			continue
		}
		if other, dup := claimed[name]; dup {
			return false, fmt.Errorf("arguments %q and %q both set %s; send it once", at+other, at+key, at+name)
		}
		claimed[name] = key
		value := object[key]
		if key != name {
			delete(object, key)
			object[name] = value
			changed = true
		}
		nested, _ := properties[name].(map[string]any)
		nestedChanged, err := canonicalValue(value, nested, at+name+".")
		if err != nil {
			return false, err
		}
		changed = changed || nestedChanged
	}
	return changed, nil
}

// propertyName returns the declared property key matches: exactly if one
// does, otherwise by case folding.
func propertyName(properties map[string]any, key string) (string, bool) {
	if _, ok := properties[key]; ok {
		return key, true
	}
	for name := range properties {
		if strings.EqualFold(name, key) {
			return name, true
		}
	}
	return "", false
}

// sortedKeys returns m's keys in order, so the duplicate error names the
// same pair every time.
func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
