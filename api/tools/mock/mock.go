package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type schema struct {
	Ref        string `json:"$ref"`
	Type       string
	Format     string
	Enum       []string
	Items      *schema
	Properties map[string]*schema
	Required   []string
	Values     *schema `json:"additionalProperties"`
}

type content struct {
	Content map[string]struct{ Schema *schema }
}

type operation struct {
	ID         string `json:"operationId"`
	Parameters []struct {
		Name, In string
		Required bool
		Schema   *schema
	}
	Body      *content `json:"requestBody"`
	Responses map[string]content
}

type mock struct {
	schemas map[string]*schema
	routes  *http.ServeMux
}

// States that let a waiting program go on, and other values that have to fit.
var chosen = map[string]string{
	"ComputeState":                 "RUNNING",
	"JobsRunLifeCycleState":        "TERMINATED",
	"JobsRunLifecycleStateV2State": "TERMINATED",
	"JobsRunResultState":           "SUCCESS",
	"SqlState":                     "RUNNING",
	"SqlStatementState":            "SUCCEEDED",
	"ComputeCommandStatus":         "Finished",
	"ComputeContextStatus":         "Running",
}

func newMock(contract []byte) (*mock, error) {
	var c struct {
		Paths      map[string]map[string]operation
		Components struct{ Schemas map[string]*schema }
	}
	if err := json.Unmarshal(contract, &c); err != nil {
		return nil, err
	}
	m := &mock{schemas: c.Components.Schemas, routes: http.NewServeMux()}
	for path, verbs := range c.Paths {
		for verb, o := range verbs {
			m.routes.HandleFunc(strings.ToUpper(verb)+" "+path, func(w http.ResponseWriter, r *http.Request) { m.serve(w, r, o) })
		}
	}
	m.routes.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		refuse(w, http.StatusNotFound, "ENDPOINT_NOT_FOUND", "The contract has no "+r.Method+" "+r.URL.Path+".")
	})
	return m, nil
}

func (m *mock) ServeHTTP(w http.ResponseWriter, r *http.Request) { m.routes.ServeHTTP(w, r) }

func refuse(w http.ResponseWriter, status int, code, message string) {
	send(w, status, map[string]any{"error_code": code, "message": message})
}

func send(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func (m *mock) serve(w http.ResponseWriter, r *http.Request, o operation) {
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); !ok || token == "" {
		refuse(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Send a token. Any text works here.")
		return
	}
	problem := m.checkQuery(o, r.URL.Query())
	if problem == "" && o.Body != nil {
		problem = m.checkBody(o, r.Body)
	}
	if problem != "" {
		refuse(w, http.StatusBadRequest, "INVALID_PARAMETER_VALUE", problem)
		return
	}
	answer := m.example(o.Responses["200"].Content["application/json"].Schema, "", nil)
	// People and groups are read by position until a page is empty.
	if from, _ := strconv.Atoi(r.URL.Query().Get("startIndex")); from > 1 {
		if page, ok := answer.(map[string]any); ok {
			page["Resources"] = []any{}
		}
	}
	send(w, http.StatusOK, answer)
}

func (m *mock) checkQuery(o operation, query url.Values) string {
	for _, p := range o.Parameters {
		if p.In != "query" {
			continue
		}
		values, sent := query[p.Name]
		delete(query, p.Name)
		if !sent {
			if p.Required {
				return p.Name + " is missing in the address"
			}
			continue
		}
		s := m.follow(p.Schema)
		if s.Type == "array" {
			s = m.follow(s.Items)
		}
		for _, text := range values {
			var value any = text
			if s.Type != "string" {
				d := json.NewDecoder(strings.NewReader(text))
				d.UseNumber()
				if d.Decode(&value) != nil {
					value = text
				}
			}
			if problem := m.check(s, value, p.Name); problem != "" {
				return problem
			}
		}
	}
	for name := range query {
		return name + " in the address isn't in the contract"
	}
	return ""
}

func (m *mock) checkBody(o operation, body io.Reader) string {
	text, err := io.ReadAll(io.LimitReader(body, 32<<20))
	if err != nil {
		return "the request couldn't be read"
	}
	if len(bytes.TrimSpace(text)) == 0 {
		text = []byte("{}")
	}
	var value any
	d := json.NewDecoder(bytes.NewReader(text))
	d.UseNumber()
	if err := d.Decode(&value); err != nil {
		return "the request isn't JSON"
	}
	return m.check(o.Body.Content["application/json"].Schema, value, "request")
}

func (m *mock) follow(s *schema) *schema {
	for s.Ref != "" {
		s = m.schemas[strings.TrimPrefix(s.Ref, "#/components/schemas/")]
	}
	return s
}

// check returns what is wrong with a value, or nothing.
func (m *mock) check(s *schema, value any, at string) string {
	s = m.follow(s)
	switch s.Type {
	case "": // anything
		return ""
	case "object":
		fields, ok := value.(map[string]any)
		if !ok {
			return at + " has to be an object"
		}
		for _, name := range s.Required {
			if _, ok := fields[name]; !ok {
				return at + "." + name + " is missing"
			}
		}
		for name, v := range fields {
			inner := s.Values
			if inner == nil {
				inner = s.Properties[name]
			}
			if inner == nil {
				return at + "." + name + " isn't in the contract"
			}
			if problem := m.check(inner, v, at+"."+name); problem != "" {
				return problem
			}
		}
		return ""
	case "array":
		items, ok := value.([]any)
		if !ok {
			return at + " has to be a list"
		}
		for i, v := range items {
			if problem := m.check(s.Items, v, fmt.Sprintf("%s[%d]", at, i)); problem != "" {
				return problem
			}
		}
		return ""
	case "string":
		text, ok := value.(string)
		if !ok {
			return at + " has to be text"
		}
		if len(s.Enum) > 0 && !slices.Contains(s.Enum, text) {
			return at + " has to be one of " + strings.Join(s.Enum, ", ")
		}
		return ""
	case "boolean":
		if _, ok := value.(bool); !ok {
			return at + " has to be true or false"
		}
		return ""
	}
	number, ok := value.(json.Number)
	if !ok {
		return at + " has to be a number"
	}
	if _, err := number.Int64(); s.Type == "integer" && err != nil {
		return at + " has to be a whole number"
	}
	return ""
}

// example makes a value with every field filled in. inside holds the types around it.
func (m *mock) example(s *schema, name string, inside []string) any {
	if s.Ref != "" {
		id := strings.TrimPrefix(s.Ref, "#/components/schemas/")
		if slices.Contains(inside, id) { // a type that contains itself ends here
			return nil
		}
		if value, ok := chosen[id]; ok {
			return value
		}
		return m.example(m.schemas[id], name, append(slices.Clone(inside), id))
	}
	switch s.Type {
	case "object":
		result := map[string]any{}
		if s.Values != nil {
			if value := m.example(s.Values, name, inside); value != nil {
				result["example"] = value
			}
		}
		for field, inner := range s.Properties {
			if value := m.example(inner, field, inside); value != nil {
				result[field] = value
			}
		}
		return result
	case "array":
		if value := m.example(s.Items, name, inside); value != nil {
			return []any{value}
		}
		return []any{}
	case "string":
		switch {
		case len(s.Enum) > 0:
			return s.Enum[0]
		case strings.HasSuffix(name, "page_token"): // there is only one page
			return ""
		case s.Format == "date-time":
			return "2026-01-02T03:04:05Z"
		case s.Format == "seconds":
			return "3s"
		}
		return "example " + strings.ReplaceAll(name, "_", " ")
	case "boolean":
		return name != "has_more"
	case "integer":
		if s.Format == "int64" {
			return int64(math.MaxInt32) + 1 // finds programs that cut long numbers
		}
		return 1
	case "number":
		return 1.5
	}
	return "example"
}
