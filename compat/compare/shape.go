package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A private keeps texts that must never be written down.
type private struct{ texts []string }

func (p *private) add(text string) {
	// Shorter ones would match by accident.
	if len(text) >= 4 && !slices.Contains(p.texts, text) {
		p.texts = append(p.texts, text)
	}
}

func (p *private) in(text string) bool {
	text = strings.ToLower(text)
	return slices.ContainsFunc(p.texts, func(t string) bool { return strings.Contains(text, strings.ToLower(t)) })
}

var (
	// Fields that have such names were named by the API. Anything else could be
	// a name that a person chose, as in a map from people to permissions.
	fieldName = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]{0,63}$`)
	errorCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,99}$`)
)

// shapeOf describes an answer by its fields and their types. It has no values.
func shapeOf(body any, hidden *private) map[string]string {
	types := map[string]map[string]bool{}
	walk("", body, hidden, types)
	shape := map[string]string{}
	for path, found := range types {
		var names []string
		for name := range found {
			names = append(names, name)
		}
		slices.Sort(names)
		shape[path] = strings.Join(names, " or ")
	}
	return shape
}

func walk(path string, value any, hidden *private, types map[string]map[string]bool) {
	if path != "" {
		if types[path] == nil {
			types[path] = map[string]bool{}
		}
		types[path][typeOf(value)] = true
	}
	switch value := value.(type) {
	case map[string]any:
		for name, inner := range value {
			if !fieldName.MatchString(name) || hidden.in(name) {
				name = "*"
			}
			walk(strings.TrimPrefix(path+"."+name, "."), inner, hidden, types)
		}
	case []any:
		for _, inner := range value {
			walk(path+"[]", inner, hidden, types)
		}
	}
}

func typeOf(value any) string {
	switch value := value.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "text"
	case json.Number:
		if strings.ContainsAny(value.String(), ".eE") {
			return "decimal number"
		}
		return "whole number"
	case []any:
		return "list"
	default:
		return "object"
	}
}

// field finds a value such as status.state or tasks.0.task_key.
func field(body any, path string) (any, bool) {
	for part := range strings.SplitSeq(path, ".") {
		switch value := body.(type) {
		case map[string]any:
			inner, ok := value[part]
			if !ok {
				return nil, false
			}
			body = inner
		case []any:
			var index int
			if _, err := fmt.Sscanf(part, "%d", &index); err != nil || index < 0 || index >= len(value) {
				return nil, false
			}
			body = value[index]
		default:
			return nil, false
		}
	}
	return body, true
}

// text gives a simple value as text, and says whether it is one.
func text(value any) (string, bool) {
	switch value := value.(type) {
	case string:
		return value, true
	case json.Number:
		return value.String(), true
	case bool:
		return fmt.Sprint(value), true
	}
	return "", false
}
