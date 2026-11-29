package tools

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/makkalot/caretz/lib/llm"
)

// maxCoerceDepth bounds recursion through nested argument types.
const maxCoerceDepth = 8

// parseToolArgs decodes a tool call's JSON arguments into target, a pointer
// to an arguments struct.
//
// Well-formed arguments take the strict json.Unmarshal path and nothing
// else. Only when that fails are the near misses small models make
// converted to the declared types: "50" for a number, "true" for a bool, a
// number for a string, an array or object sent as a JSON string, and a
// single item where an array is expected. Anything that still does not fit
// is reported one line per field, with the expected type and the value
// received, so the model can fix the call in one retry.
func parseToolArgs(toolCall llm.ToolCall, target any) error {
	raw := []byte(strings.TrimSpace(toolCall.Arguments))
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	strictErr := json.Unmarshal(raw, target)
	if strictErr == nil {
		return nil
	}
	rv := reflect.ValueOf(target)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return strictErr
	}
	if !json.Valid(raw) {
		return fmt.Errorf("arguments are not valid JSON (%v); send one JSON object", strictErr)
	}
	t := rv.Elem().Type()
	coerced := coerceJSON(t, raw, 0)
	fresh := reflect.New(t)
	if err := json.Unmarshal(coerced, fresh.Interface()); err == nil {
		rv.Elem().Set(fresh.Elem())
		return nil
	}
	if lines := argFieldErrors("", t, coerced, 0); len(lines) > 0 {
		return errors.New(strings.Join(lines, "\n"))
	}
	return strictErr
}

// withUnexpectedArgs adds the argument keys the tool does not take to a
// missing-argument error, since a misnamed key is its usual cause.
func withUnexpectedArgs(toolCall llm.ToolCall, target any, err error) error {
	t := reflect.TypeOf(target)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return err
	}
	var sent map[string]json.RawMessage
	if json.Unmarshal([]byte(toolCall.Arguments), &sent) != nil || len(sent) == 0 {
		return err
	}
	fields := argFieldsFor(t)
	var unexpected []string
	for key := range sent {
		if _, ok := fields.lookup(key); !ok {
			unexpected = append(unexpected, key)
		}
	}
	if len(unexpected) == 0 {
		return err
	}
	sort.Strings(unexpected)
	return fmt.Errorf("%w; unexpected arguments: %s; this tool takes: %s", err, strings.Join(unexpected, ", "), strings.Join(fields.names, ", "))
}

type argField struct {
	name string
	typ  reflect.Type
}

type argFields struct {
	byName map[string]argField
	names  []string
}

// lookup finds a field by its JSON key, falling back to a case-insensitive
// match as encoding/json does.
func (f *argFields) lookup(key string) (argField, bool) {
	if field, ok := f.byName[key]; ok {
		return field, true
	}
	for name, field := range f.byName {
		if strings.EqualFold(name, key) {
			return field, true
		}
	}
	return argField{}, false
}

var argFieldsCache sync.Map // reflect.Type -> *argFields

func argFieldsFor(t reflect.Type) *argFields {
	if cached, ok := argFieldsCache.Load(t); ok {
		return cached.(*argFields)
	}
	fields := &argFields{byName: map[string]argField{}}
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		name := sf.Name
		if tag, ok := sf.Tag.Lookup("json"); ok {
			if tag == "-" {
				continue
			}
			if tagName, _, _ := strings.Cut(tag, ","); tagName != "" {
				name = tagName
			}
		}
		fields.byName[name] = argField{name: name, typ: sf.Type}
		fields.names = append(fields.names, name)
	}
	actual, _ := argFieldsCache.LoadOrStore(t, fields)
	return actual.(*argFields)
}

var (
	jsonUnmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
	textUnmarshalerType = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()
)

// hasCustomDecoding reports a type that decodes itself, whose JSON shape
// coercion must not guess at.
func hasCustomDecoding(t reflect.Type) bool {
	p := reflect.PointerTo(t)
	return t.Implements(jsonUnmarshalerType) || p.Implements(jsonUnmarshalerType) ||
		t.Implements(textUnmarshalerType) || p.Implements(textUnmarshalerType)
}

func derefType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func isJSONNull(raw []byte) bool {
	return bytes.Equal(raw, []byte("null"))
}

// jsonStringValue returns the decoded contents of raw when it is a JSON string.
func jsonStringValue(raw []byte) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// embeddedJSON returns the JSON document carried inside a JSON string when it
// starts with open ('[' or '{').
func embeddedJSON(raw []byte, open byte) ([]byte, bool) {
	s, ok := jsonStringValue(raw)
	if !ok {
		return nil, false
	}
	inner := []byte(strings.TrimSpace(s))
	if len(inner) == 0 || inner[0] != open || !json.Valid(inner) {
		return nil, false
	}
	return inner, true
}

func isJSONScalar(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	switch raw[0] {
	case '{', '[', 'n':
		return false
	}
	return true
}

// coerceJSON converts raw toward the JSON shape t decodes from, leaving
// anything it cannot convert safely unchanged for the strict decoder to
// report.
func coerceJSON(t reflect.Type, raw []byte, depth int) []byte {
	raw = bytes.TrimSpace(raw)
	t = derefType(t)
	if depth > maxCoerceDepth || len(raw) == 0 || isJSONNull(raw) || hasCustomDecoding(t) {
		return raw
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return coerceInteger(raw)
	case reflect.Float32, reflect.Float64:
		return coerceFloat(raw)
	case reflect.Bool:
		return coerceBool(raw)
	case reflect.String:
		return coerceString(raw)
	case reflect.Struct:
		return coerceStruct(t, raw, depth)
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return raw
		}
		return coerceSlice(t, raw, depth)
	}
	return raw
}

func coerceInteger(raw []byte) []byte {
	text := string(raw)
	if s, ok := jsonStringValue(raw); ok {
		text = strings.TrimSpace(s)
	} else if raw[0] == 't' || raw[0] == 'f' {
		return raw
	}
	if _, err := strconv.ParseInt(text, 10, 64); err == nil {
		return []byte(text)
	}
	if f, err := strconv.ParseFloat(text, 64); err == nil && f == math.Trunc(f) && math.Abs(f) < 1<<53 {
		return []byte(strconv.FormatInt(int64(f), 10))
	}
	return raw
}

func coerceFloat(raw []byte) []byte {
	s, ok := jsonStringValue(raw)
	if !ok {
		return raw
	}
	s = strings.TrimSpace(s)
	if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
		return []byte(strconv.FormatFloat(f, 'g', -1, 64))
	}
	return raw
}

func coerceBool(raw []byte) []byte {
	text := string(raw)
	if s, ok := jsonStringValue(raw); ok {
		text = strings.ToLower(strings.TrimSpace(s))
	}
	switch text {
	case "true", "yes", "1":
		return []byte("true")
	case "false", "no", "0":
		return []byte("false")
	}
	return raw
}

func coerceString(raw []byte) []byte {
	if raw[0] == '"' || !isJSONScalar(raw) {
		return raw
	}
	quoted, err := json.Marshal(string(raw))
	if err != nil {
		return raw
	}
	return quoted
}

func coerceStruct(t reflect.Type, raw []byte, depth int) []byte {
	if inner, ok := embeddedJSON(raw, '{'); ok {
		raw = inner
	}
	if raw[0] != '{' {
		return raw
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return raw
	}
	fields := argFieldsFor(t)
	for key, value := range object {
		if field, ok := fields.lookup(key); ok {
			object[key] = coerceJSON(field.typ, value, depth+1)
		}
	}
	out, err := json.Marshal(object)
	if err != nil {
		return raw
	}
	return out
}

func coerceSlice(t reflect.Type, raw []byte, depth int) []byte {
	elem := derefType(t.Elem())
	objectElem := elem.Kind() == reflect.Struct || elem.Kind() == reflect.Map
	if inner, ok := embeddedJSON(raw, '['); ok {
		raw = inner
	} else if inner, ok := embeddedJSON(raw, '{'); ok && objectElem {
		raw = wrapJSONArray(inner)
	}
	switch {
	case raw[0] == '{' && objectElem, isJSONScalar(raw) && !objectElem:
		raw = wrapJSONArray(raw)
	}
	if raw[0] != '[' {
		return raw
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return raw
	}
	for i, item := range items {
		items[i] = coerceJSON(t.Elem(), item, depth+1)
	}
	out, err := json.Marshal(items)
	if err != nil {
		return raw
	}
	return out
}

func wrapJSONArray(raw []byte) []byte {
	out := make([]byte, 0, len(raw)+2)
	out = append(out, '[')
	out = append(out, raw...)
	return append(out, ']')
}

// argFieldErrors lists, one line per field, the values in raw that still do
// not decode into t.
func argFieldErrors(path string, t reflect.Type, raw []byte, depth int) []string {
	raw = bytes.TrimSpace(raw)
	t = derefType(t)
	if depth > maxCoerceDepth || isJSONNull(raw) {
		return nil
	}
	if hasCustomDecoding(t) {
		if json.Unmarshal(raw, reflect.New(t).Interface()) != nil {
			return []string{argTypeLine(path, t, raw)}
		}
		return nil
	}
	switch t.Kind() {
	case reflect.Struct:
		var object map[string]json.RawMessage
		if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &object) != nil {
			return []string{argTypeLine(path, t, raw)}
		}
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		fields := argFieldsFor(t)
		var lines []string
		for _, key := range keys {
			field, ok := fields.lookup(key)
			if !ok {
				continue
			}
			lines = append(lines, argFieldErrors(joinArgPath(path, field.name), field.typ, object[key], depth+1)...)
		}
		return lines
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			break
		}
		var items []json.RawMessage
		if len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &items) != nil {
			return []string{argTypeLine(path, t, raw)}
		}
		var lines []string
		for i, item := range items {
			lines = append(lines, argFieldErrors(fmt.Sprintf("%s[%d]", path, i), t.Elem(), item, depth+1)...)
		}
		return lines
	}
	if json.Unmarshal(raw, reflect.New(t).Interface()) != nil {
		return []string{argTypeLine(path, t, raw)}
	}
	return nil
}

func joinArgPath(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func argTypeLine(path string, t reflect.Type, raw []byte) string {
	if path == "" {
		path = "arguments"
	}
	return fmt.Sprintf("%s: expected %s, got %s", path, argTypeName(t), argValuePreview(raw))
}

func argTypeName(t reflect.Type) string {
	t = derefType(t)
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "integer"
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "non-negative integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Bool:
		return "boolean"
	case reflect.String:
		return "string"
	case reflect.Slice, reflect.Array:
		elem := derefType(t.Elem())
		if elem.Kind() == reflect.Struct || elem.Kind() == reflect.Map {
			return "array of objects"
		}
		return "array of " + argTypeName(elem) + " values"
	case reflect.Struct, reflect.Map:
		return "object"
	}
	return "value"
}

const argPreviewBytes = 40

func argValuePreview(raw []byte) string {
	if len(raw) <= argPreviewBytes {
		return string(raw)
	}
	cut := argPreviewBytes
	for cut > 0 && raw[cut]&0xC0 == 0x80 {
		cut--
	}
	return string(raw[:cut]) + "..."
}
