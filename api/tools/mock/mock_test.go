package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/databricks/databricks-sdk-go"
)

func contract(t *testing.T) []byte {
	t.Helper()
	text, err := os.ReadFile("../../compatible.json")
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// The library fills in every field of every request, the mock server checks each against
// the contract, and the library has to understand every field of the answer.
func TestTheLibraryAgreesWithTheContract(t *testing.T) {
	text := contract(t)
	handler, err := newMock(text)
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	var asked, sent []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") { // the library looks for settings of the server
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, r)
		if calls++; calls == 1 {
			asked, sent = body, recorder.Body.Bytes()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(recorder.Code)
		w.Write(recorder.Body.Bytes())
	}))
	defer server.Close()
	workspace, err := databricks.NewWorkspaceClient(&databricks.Config{Host: server.URL, Token: "made-up"})
	if err != nil {
		t.Fatal(err)
	}
	groups := map[string]reflect.Value{}
	for _, field := range reflect.ValueOf(workspace).Elem().Fields() {
		if field.Kind() == reflect.Interface && !field.IsNil() && field.Elem().Kind() == reflect.Pointer {
			group := field.Elem().Type().Elem()
			groups[group.PkgPath()[strings.LastIndex(group.PkgPath(), "/")+1:]+"."+strings.ToLower(group.Name())] = field.Elem()
		}
	}

	var c struct {
		Paths map[string]map[string]struct {
			Source string   `json:"x-source"`
			Body   *content `json:"requestBody"`
		}
	}
	if err := json.Unmarshal(text, &c); err != nil {
		t.Fatal(err)
	}
	for _, verbs := range c.Paths {
		for _, o := range verbs {
			t.Run(o.Source, func(t *testing.T) {
				parts := strings.Split(o.Source, ".")
				group := groups[parts[0]+"."+strings.ToLower(parts[1])+"api"]
				if !group.IsValid() {
					t.Fatal("the library's client doesn't have this group")
				}
				method := group.MethodByName(parts[2])
				if !method.IsValid() {
					t.Fatal("the library's client doesn't have this operation")
				}
				calls, asked, sent = 0, nil, nil
				arguments := []reflect.Value{reflect.ValueOf(context.Background())}
				if method.Type().NumIn() > 1 && !method.Type().IsVariadic() {
					request := reflect.New(method.Type().In(1)).Elem()
					fill(request, nil)
					arguments = append(arguments, request)
				}
				results := method.Call(arguments)
				got := results[0]
				if next := got.MethodByName("Next"); next.IsValid() {
					results = next.Call(arguments[:1])
					got = results[0]
				}
				if err, ok := results[len(results)-1].Interface().(error); ok {
					t.Fatalf("%v\nasked %s", err, asked)
				}
				if calls == 0 {
					t.Fatal("nothing was sent")
				}
				if o.Body != nil {
					handler.everyField(t, o.Body.Content["application/json"].Schema, asked)
				}
				if len(results) == 2 {
					sameAnswer(t, got, sent)
				}
			})
		}
	}
}

// everyField fails if the contract knows a field that the library didn't send.
func (m *mock) everyField(t *testing.T, s *schema, asked []byte) {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(asked, &fields); err != nil && len(s.Properties) > 0 {
		t.Fatalf("the library sent %q", asked)
	}
	for name := range s.Properties {
		if _, ok := fields[name]; !ok {
			t.Errorf("the library doesn't send %s", name)
		}
	}
}

// sameAnswer writes what the library understood as JSON again and looks for lost fields.
func sameAnswer(t *testing.T, got reflect.Value, sent []byte) {
	t.Helper()
	for got.Kind() == reflect.Pointer && got.Elem().Kind() == reflect.Struct {
		response := got.Elem().FieldByName("Response") // a type that waits holds the answer
		if !response.IsValid() || !strings.HasPrefix(got.Elem().Type().Name(), "Wait") {
			break
		}
		got = response
	}
	text, err := json.Marshal(got.Interface())
	if err != nil {
		t.Fatal(err)
	}
	var want, understood any
	if json.Unmarshal(sent, &want) != nil || json.Unmarshal(text, &understood) != nil {
		t.Fatal("not JSON")
	}
	want, understood = withoutEmpty(want), withoutEmpty(understood)
	if reflect.DeepEqual(want, understood) {
		return
	}
	// A list gives one thing at a time.
	if fields, ok := want.(map[string]any); ok {
		for _, value := range fields {
			if list, ok := value.([]any); ok && len(list) == 1 && reflect.DeepEqual(list[0], understood) {
				return
			}
		}
	}
	t.Errorf("sent       %s\nunderstood %s", sent, text)
}

// withoutEmpty removes what the library leaves out when it writes JSON.
func withoutEmpty(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for name, inner := range v {
			if inner = withoutEmpty(inner); inner == nil {
				delete(v, name)
			} else {
				v[name] = inner
			}
		}
		if len(v) == 0 {
			return nil
		}
	case []any:
		for i := range v {
			v[i] = withoutEmpty(v[i])
		}
		if len(v) == 0 {
			return nil
		}
	case string:
		if v == "" {
			return nil
		}
	case bool:
		if !v {
			return nil
		}
	}
	return value
}

// fill sets every field that is sent. inside holds the types around it.
func fill(v reflect.Value, inside []reflect.Type) {
	switch v.Kind() {
	case reflect.String:
		v.SetString("example")
		if values := v.Addr().MethodByName("Values"); values.IsValid() {
			v.Set(values.Call(nil)[0].Index(0))
		}
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(7)
	case reflect.Float64:
		v.SetFloat(1.5)
	case reflect.Interface:
		v.Set(reflect.ValueOf("example"))
	case reflect.Pointer:
		for _, t := range inside {
			if t == v.Type().Elem() {
				return
			}
		}
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem(), inside)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), inside)
	case reflect.Map:
		value := reflect.New(v.Type().Elem()).Elem()
		fill(value, inside)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(reflect.ValueOf("example").Convert(v.Type().Key()), value)
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() && f.Name != "ForceSendFields" {
				fill(v.Field(i), append(inside[:len(inside):len(inside)], v.Type()))
			}
		}
	}
}

func TestRefusals(t *testing.T) {
	m, err := newMock(contract(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		method, path, body, token string
		status                    int
		says                      string
	}{
		"no token":          {"GET", "/api/2.1/clusters/list", "", "", 401, "UNAUTHENTICATED"},
		"unknown operation": {"GET", "/api/2.0/nothing", "", "x", 404, "ENDPOINT_NOT_FOUND"},
		"missing field":     {"POST", "/api/2.0/workspace/mkdirs", `{}`, "x", 400, "request.path is missing"},
		"unknown field":     {"POST", "/api/2.0/workspace/mkdirs", `{"path":"/a","pat":1}`, "x", 400, "request.pat isn't in the contract"},
		"wrong type":        {"POST", "/api/2.0/workspace/mkdirs", `{"path":1}`, "x", 400, "request.path has to be text"},
		"wrong value":       {"POST", "/api/2.0/workspace/import", `{"path":"/a","format":"PDF"}`, "x", 400, "request.format has to be one of"},
		"not JSON":          {"POST", "/api/2.0/workspace/mkdirs", `{`, "x", 400, "isn't JSON"},
		"missing parameter": {"GET", "/api/2.0/workspace/list", "", "x", 400, "path is missing"},
		"unknown parameter": {"GET", "/api/2.0/workspace/list?path=/&deep=1", "", "x", 400, "deep in the address"},
		"wrong parameter":   {"GET", "/api/2.2/jobs/list?limit=many", "", "x", 400, "limit has to be a number"},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
			if c.token != "" {
				r.Header.Set("Authorization", "Bearer "+c.token)
			}
			w := httptest.NewRecorder()
			m.ServeHTTP(w, r)
			if w.Code != c.status || !strings.Contains(w.Body.String(), c.says) {
				t.Errorf("got %d %s", w.Code, w.Body)
			}
		})
	}
}
