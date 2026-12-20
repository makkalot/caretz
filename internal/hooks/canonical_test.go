package hooks

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// editSchema is the shape of caretz's Edit tool schema: a path and a list
// of edits.
var editSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"file_path": map[string]any{"type": "string"},
		"edits": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"old_text": map[string]any{"type": "string"},
					"new_text": map[string]any{"type": "string"},
				},
			},
		},
	},
}

var bashSchema = map[string]any{"type": "object", "properties": map[string]any{
	"command":         map[string]any{"type": "string"},
	"timeout_seconds": map[string]any{"type": "number"},
	"subagent_type":   map[string]any{"type": "string"},
}}

func decode(t *testing.T, arguments string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(arguments), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCanonicalArgumentsFoldsKeys(t *testing.T) {
	tests := []struct {
		name, in string
		schema   map[string]any
		want     string
	}{
		{"exact keys stay", `{"command":"ls"}`, bashSchema, `{"command":"ls"}`},
		{"case", `{"Command":"git push","TIMEOUT_SECONDS":5}`, bashSchema, `{"command":"git push","timeout_seconds":5}`},
		// encoding/json folds U+017F (long s) to s, so the tool reads it.
		{"unicode folding", `{"ſubagent_type":"reviewer"}`, bashSchema, `{"subagent_type":"reviewer"}`},
		{"nested items", `{"File_Path":"a.go","Edits":[{"OLD_TEXT":"a","New_Text":"b"}]}`, editSchema, `{"file_path":"a.go","edits":[{"old_text":"a","new_text":"b"}]}`},
		{"undeclared keys stay", `{"command":"ls","extra":1}`, bashSchema, `{"command":"ls","extra":1}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := CanonicalArguments(test.in, test.schema)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decode(t, got), decode(t, test.want)) {
				t.Fatalf("CanonicalArguments(%s) = %s, want %s", test.in, got, test.want)
			}
		})
	}
}

func TestCanonicalArgumentsRefusesKeysThatFoldTogether(t *testing.T) {
	for _, in := range []string{
		`{"command":"ls","Command":"git push"}`,
		`{"file_path":"a.go","edits":[{"old_text":"a","Old_Text":"x","new_text":"b"}]}`,
	} {
		schema := bashSchema
		if strings.Contains(in, "edits") {
			schema = editSchema
		}
		if _, err := CanonicalArguments(in, schema); err == nil || !strings.Contains(err.Error(), "send it once") {
			t.Errorf("CanonicalArguments(%s) error = %v, want a duplicate-key refusal", in, err)
		}
	}
}

func TestCanonicalArgumentsLeavesOtherInputAlone(t *testing.T) {
	for _, in := range []string{"", "not json", `["a"]`, `"text"`} {
		if got, err := CanonicalArguments(in, bashSchema); err != nil || got != in {
			t.Errorf("CanonicalArguments(%q) = %q, %v; want it unchanged", in, got, err)
		}
	}
}
