// Command extract writes the compatible part of the API contract. It reads paths and
// shapes from the source of databricks-sdk-go (Apache-2.0), at the version and checksum
// in go.mod, for the operations listed in api/operations.json.
//
// It takes names, types and allowed values only. Descriptions stay behind. The library is
// generated code with few patterns: anything unfamiliar is an error, never a guess.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const library = "github.com/databricks/databricks-sdk-go"

type object = map[string]any

func main() {
	log.SetFlags(0)
	if len(os.Args) != 3 {
		log.Fatal("usage: extract operations.json contract.json")
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		log.Fatal(err)
	}
}

func run(from, to string) error {
	text, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	// Roadmap item, service, group of operations, names.
	var chosen map[string]map[string]map[string][]string
	if err := json.Unmarshal(text, &chosen); err != nil {
		return fmt.Errorf("%s: %w", from, err)
	}
	out, err := exec.Command("go", "mod", "download", "-json", library).Output()
	if err != nil {
		return fmt.Errorf("finding the library: %w", err)
	}
	var module struct{ Dir, Version string }
	if err := json.Unmarshal(out, &module); err != nil {
		return err
	}

	x := &extractor{dir: module.Dir, packages: map[string]*source{}, paths: object{}, schemas: object{}}
	for _, item := range slices.Sorted(maps.Keys(chosen)) {
		for _, service := range slices.Sorted(maps.Keys(chosen[item])) {
			for _, group := range slices.Sorted(maps.Keys(chosen[item][service])) {
				for _, name := range chosen[item][service][group] {
					if err := x.operation(item, service, group, name); err != nil {
						return fmt.Errorf("%s %s.%s: %w", service, group, name, err)
					}
				}
			}
		}
	}
	contract := object{
		"openapi": "3.0.3",
		"info": object{
			"title":   "The compatible API",
			"version": "0.1.0",
			"description": "Operations that programs written for Databricks call. Generated from the source of " + library + " " + module.Version +
				" (Apache-2.0, Copyright 2022 Databricks, Inc.): don't edit it. Choose operations in operations.json, then run npm run generate in api/.",
			"license": object{"name": "Apache 2.0", "url": "http://www.apache.org/licenses/LICENSE-2.0.html"},
		},
		"servers":    []any{object{"url": "/"}},
		"security":   []any{object{"token": []any{}}},
		"paths":      x.paths,
		"components": object{"schemas": x.schemas, "securitySchemes": object{"token": object{"type": "http", "scheme": "bearer"}}},
	}
	result, err := json.MarshalIndent(contract, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(to, append(result, '\n'), 0o644)
}

// source is one parsed package of the library.
type source struct {
	types   map[string]ast.Expr
	values  map[string][]string // allowed values of a named string
	methods map[string]*ast.FuncDecl
}

type extractor struct {
	dir            string
	packages       map[string]*source
	paths, schemas object
}

func (x *extractor) load(name string) (*source, error) {
	if s, ok := x.packages[name]; ok {
		return s, nil
	}
	files, err := filepath.Glob(filepath.Join(x.dir, "service", name, "*.go"))
	if err != nil {
		return nil, err
	}
	s := &source{types: map[string]ast.Expr{}, values: map[string][]string{}, methods: map[string]*ast.FuncDecl{}}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, declared := range parsed.Decls {
			switch d := declared.(type) {
			case *ast.FuncDecl:
				if d.Recv != nil {
					if star, ok := d.Recv.List[0].Type.(*ast.StarExpr); ok {
						if receiver, ok := star.X.(*ast.Ident); ok {
							s.methods[receiver.Name+"."+d.Name.Name] = d
						}
					}
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch v := spec.(type) {
					case *ast.TypeSpec:
						s.types[v.Name.Name] = v.Type
					case *ast.ValueSpec:
						named, ok := v.Type.(*ast.Ident)
						if d.Tok != token.CONST || !ok || len(v.Values) != 1 {
							continue
						}
						if literal, ok := v.Values[0].(*ast.BasicLit); ok && literal.Kind == token.STRING {
							value, err := strconv.Unquote(literal.Value)
							if err != nil {
								return nil, err
							}
							s.values[named.Name] = append(s.values[named.Name], value)
						}
					}
				}
			}
		}
	}
	if len(s.types) == 0 {
		return nil, fmt.Errorf("the library has no service %q", name)
	}
	x.packages[name] = s
	return s, nil
}

func (x *extractor) operation(item, service, group, name string) error {
	s, err := x.load(service)
	if err != nil {
		return err
	}
	// The operation that asks for one page of a list is called internalList.
	method := s.methods[group+"Impl.internal"+name]
	if method == nil {
		method = s.methods[group+"Impl."+name]
	}
	if method == nil {
		return errors.New("the library doesn't have it")
	}
	call, err := readCall(method)
	if err != nil {
		return err
	}

	var request *ast.StructType
	params := method.Type.Params.List
	if len(params) == 2 {
		named, ok := params[1].Type.(*ast.Ident)
		if !ok {
			return errors.New("the request isn't a type of the same service")
		}
		if request, ok = s.types[named.Name].(*ast.StructType); !ok {
			return fmt.Errorf("%s isn't a struct", named.Name)
		}
	} else if len(params) != 1 {
		return fmt.Errorf("%d parameters", len(params))
	}

	parameters := []any{}
	for _, field := range call.inPath {
		parameters = append(parameters, object{"name": wireName(field), "in": "path", "required": true, "schema": object{"type": "string"}})
	}
	inBody := []field{}
	if request != nil {
		fields, err := x.fields(service, request)
		if err != nil {
			return err
		}
		known := map[string]bool{}
		for _, f := range fields {
			known[f.name] = true
			if at := slices.Index(call.inPath, f.name); at >= 0 {
				parameters[at].(object)["schema"] = f.schema
			}
			// This is how the library's client sends a request.
			if call.method == "GET" || call.method == "DELETE" {
				if f.query != "" {
					more, err := x.inAddress(f.query, f.required, f.schema)
					if err != nil {
						return err
					}
					parameters = append(parameters, more...)
				}
			} else if f.body != "" {
				inBody = append(inBody, f)
			}
			if f.query == "" && f.body == "" && !slices.Contains(call.inPath, f.name) {
				return fmt.Errorf("%s is sent in a way that this program doesn't know", f.name)
			}
		}
		for _, field := range call.inPath {
			if !known[field] {
				return fmt.Errorf("the path uses %s, which the request doesn't have", field)
			}
		}
	}

	answer := object{"type": "object"}
	if results := method.Type.Results.List; len(results) == 2 {
		star, ok := results[0].Type.(*ast.StarExpr)
		if !ok {
			return errors.New("the answer isn't a pointer to a type")
		}
		if answer, err = x.schema(service, star.X); err != nil {
			return err
		}
	}
	operation := object{
		"operationId": strings.TrimSuffix(group, "V2") + name,
		"tags":        []any{item},
		"x-source":    service + "." + group + "." + name,
		"parameters":  parameters,
		"responses": object{
			"200":     object{"description": "Done", "content": object{"application/json": object{"schema": answer}}},
			"default": object{"description": "Refused or failed", "content": object{"application/json": object{"schema": object{"$ref": "#/components/schemas/Error"}}}},
		},
	}
	if call.method != "GET" && call.method != "DELETE" {
		operation["requestBody"] = object{"required": true, "content": object{"application/json": object{"schema": structure(inBody)}}}
	}
	x.schemas["Error"] = object{
		"type": "object", "required": []any{"error_code", "message"},
		"properties": object{"error_code": object{"type": "string"}, "message": object{"type": "string"}},
	}
	at, ok := x.paths[call.path].(object)
	if !ok {
		at = object{}
		x.paths[call.path] = at
	}
	verb := strings.ToLower(call.method)
	if at[verb] != nil {
		return fmt.Errorf("%s %s is chosen twice", call.method, call.path)
	}
	at[verb] = operation
	return nil
}

// inAddress lists what one field adds to the address. Fields inside it get a dot:
// filter_by.is_pinned.
func (x *extractor) inAddress(name string, required bool, schema object) ([]any, error) {
	inner := schema
	if reference, ok := schema["$ref"].(string); ok {
		inner = x.schemas[strings.TrimPrefix(reference, "#/components/schemas/")].(object)
	}
	if inner["type"] != "object" {
		return []any{object{"name": name, "in": "query", "required": required, "schema": schema}}, nil
	}
	properties, ok := inner["properties"].(object)
	if !ok {
		return nil, fmt.Errorf("%s can't be sent in an address", name)
	}
	needed, _ := inner["required"].([]any)
	var parameters []any
	for _, field := range slices.Sorted(maps.Keys(properties)) {
		more, err := x.inAddress(name+"."+field, required && slices.Contains(needed, any(field)), properties[field].(object))
		if err != nil {
			return nil, err
		}
		parameters = append(parameters, more...)
	}
	return parameters, nil
}

type call struct {
	method, path string
	inPath       []string // fields of the request, in order
}

// readCall finds `path := ...` and `a.client.Do(ctx, http.MethodGet, path, ...)`.
func readCall(method *ast.FuncDecl) (call, error) {
	var c call
	var failed error
	fail := func(text string) { failed = errors.Join(failed, errors.New(text)) }
	ast.Inspect(method.Body, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.AssignStmt:
			if len(n.Lhs) != 1 || len(n.Rhs) != 1 {
				return true
			}
			if index, ok := n.Lhs[0].(*ast.IndexExpr); ok && isNamed(index.X, "queryParams") {
				fail("it sets a query parameter by hand")
			}
			if !isNamed(n.Lhs[0], "path") {
				return true
			}
			switch v := n.Rhs[0].(type) {
			case *ast.BasicLit:
				c.path, _ = strconv.Unquote(v.Value)
			case *ast.CallExpr:
				format, ok := v.Args[0].(*ast.BasicLit)
				if !ok {
					fail("the path isn't a plain text")
					return true
				}
				c.path, _ = strconv.Unquote(format.Value)
				for _, argument := range v.Args[1:] {
					field, ok := argument.(*ast.SelectorExpr)
					if !ok || !isNamed(field.X, "request") {
						fail("the path uses something other than a field of the request")
						return true
					}
					c.inPath = append(c.inPath, field.Sel.Name)
					c.path = strings.Replace(c.path, "%v", "{"+wireName(field.Sel.Name)+"}", 1)
				}
			}
		case *ast.CallExpr:
			do, ok := n.Fun.(*ast.SelectorExpr)
			if !ok || do.Sel.Name != "Do" {
				return true
			}
			if len(n.Args) != 7 || c.method != "" {
				fail("it calls the server in an unfamiliar way")
				return true
			}
			if verb, ok := n.Args[1].(*ast.SelectorExpr); ok {
				c.method = strings.ToUpper(strings.TrimPrefix(verb.Sel.Name, "Method"))
			}
			if !isNamed(n.Args[5], "request") && !isNamed(n.Args[5], "nil") {
				fail("it sends only a part of the request")
			}
		}
		return true
	})
	if failed == nil && (c.method == "" || !strings.HasPrefix(c.path, "/api/") || strings.Contains(c.path, "%")) {
		fail("no method or path found")
	}
	return c, failed
}

func isNamed(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

type field struct {
	name        string // in Go
	query, body string // on the wire, empty if it isn't sent there
	required    bool
	schema      object
}

// fields reads a struct. Its tags say where each field goes.
func (x *extractor) fields(service string, s *ast.StructType) ([]field, error) {
	var found []field
	for _, f := range s.Fields.List {
		if len(f.Names) != 1 || f.Tag == nil {
			return nil, errors.New("a struct has a field without a name or a tag")
		}
		name := f.Names[0].Name
		if name == "ForceSendFields" { // only for the library itself
			continue
		}
		text, err := strconv.Unquote(f.Tag.Value)
		if err != nil {
			return nil, err
		}
		tag := reflect.StructTag(text)
		body, bodyOptions, _ := strings.Cut(tag.Get("json"), ",")
		query, queryOptions, _ := strings.Cut(tag.Get("url"), ",")
		if body == "-" {
			body = ""
		}
		if query == "-" {
			query = ""
		}
		options := bodyOptions
		if body == "" {
			options = queryOptions
		}
		schema, err := x.schema(service, f.Type)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		found = append(found, field{name: name, query: query, body: body, required: !strings.Contains(options, "omitempty"), schema: schema})
	}
	return found, nil
}

// structure is the schema of a JSON object with these fields.
func structure(fields []field) object {
	properties, required := object{}, []any{}
	for _, f := range fields {
		if f.body == "" {
			continue
		}
		properties[f.body] = f.schema
		if f.required {
			required = append(required, f.body)
		}
	}
	result := object{"type": "object", "properties": properties}
	if len(required) > 0 {
		result["required"] = required
	}
	return result
}

func (x *extractor) schema(service string, e ast.Expr) (object, error) {
	switch t := e.(type) {
	case *ast.StarExpr:
		return x.schema(service, t.X)
	case *ast.InterfaceType:
		return object{}, nil
	case *ast.ArrayType:
		items, err := x.schema(service, t.Elt)
		return object{"type": "array", "items": items}, err
	case *ast.MapType:
		values, err := x.schema(service, t.Value)
		return object{"type": "object", "additionalProperties": values}, err
	case *ast.SelectorExpr:
		switch from := t.X.(*ast.Ident).Name; from {
		case "time":
			return object{"type": "string", "format": "date-time"}, nil
		case "duration": // such as 3.5s
			return object{"type": "string", "format": "seconds"}, nil
		case "fieldmask":
			return object{"type": "string"}, nil
		default:
			return x.named(from, t.Sel.Name)
		}
	case *ast.Ident:
		switch t.Name {
		case "string":
			return object{"type": "string"}, nil
		case "bool":
			return object{"type": "boolean"}, nil
		case "int":
			return object{"type": "integer"}, nil
		case "int64":
			return object{"type": "integer", "format": "int64"}, nil
		case "float64":
			return object{"type": "number", "format": "double"}, nil
		case "any":
			return object{}, nil
		}
		return x.named(service, t.Name)
	}
	return nil, fmt.Errorf("unfamiliar type %T", e)
}

// named adds a type of the library to the contract and returns a reference to it.
func (x *extractor) named(service, name string) (object, error) {
	id := strings.ToUpper(service[:1]) + service[1:] + name
	reference := object{"$ref": "#/components/schemas/" + id}
	if x.schemas[id] != nil {
		return reference, nil
	}
	s, err := x.load(service)
	if err != nil {
		return nil, err
	}
	switch t := s.types[name].(type) {
	case *ast.StructType:
		x.schemas[id] = object{} // a type can contain itself
		fields, err := x.fields(service, t)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
		x.schemas[id] = structure(fields)
	case *ast.Ident:
		if t.Name != "string" || len(s.values[name]) == 0 {
			return nil, fmt.Errorf("%s has no list of values", id)
		}
		values := slices.Clone(s.values[name])
		slices.Sort(values)
		x.schemas[id] = object{"type": "string", "enum": values}
	default:
		return nil, fmt.Errorf("%s is missing or unfamiliar", id)
	}
	return reference, nil
}

var humps = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// wireName turns ClusterId into cluster_id. The library doesn't say what a part of a
// path is called, and clients never send its name.
func wireName(field string) string {
	return strings.ToLower(humps.ReplaceAllString(field, "${1}_${2}"))
}
