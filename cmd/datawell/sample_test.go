package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/store/storetest"
)

// shop plays the server, with a catalog in memory.
type shop struct {
	schema string // its comment
	tables map[string]string
	shared map[string]string
	did    int
	fails  string // the statement that starts with this doesn't work
	gone   bool   // statements are forgotten
	note   string // the notebook
	full   bool   // no more of them fit
}

func (s *shop) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	last := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch {
	case r.Header.Get("Authorization") != "Bearer secret":
		w.WriteHeader(http.StatusUnauthorized)
	case strings.Contains(r.URL.Path, "/schemas/") && r.Method == http.MethodPatch:
		var sent struct{ Comment string }
		_ = json.NewDecoder(r.Body).Decode(&sent)
		s.schema = sent.Comment
	case strings.Contains(r.URL.Path, "/schemas/") && s.schema != "":
		answer(map[string]string{"comment": s.schema})
	case strings.Contains(r.URL.Path, "/tables/") && s.tables[last] != "":
		answer(struct{}{})
	case r.URL.Path == "/api/2.0/permissions/notebooks/7" && r.Method == http.MethodPatch:
		data, _ := io.ReadAll(r.Body)
		s.shared["notebook"] = string(data)
	case strings.Contains(r.URL.Path, "/permissions/") && r.Method == http.MethodPatch:
		var sent struct{ Changes []struct{ Add []string } }
		_ = json.NewDecoder(r.Body).Decode(&sent)
		s.shared[last] = sent.Changes[0].Add[0]
	case last == "get-status" && s.note != "":
		answer(map[string]int{"object_id": 7})
	case last == "import" && s.full:
		w.WriteHeader(http.StatusInternalServerError)
		answer(map[string]string{"message": "no space"})
	case last == "import":
		var sent struct {
			Path    string
			Content []byte
		}
		_ = json.NewDecoder(r.Body).Decode(&sent)
		s.note = sent.Path + "\n" + string(sent.Content)
	case strings.HasSuffix(r.URL.Path, "/warehouses"):
		_, _ = io.WriteString(w, `{"warehouses": [{"id": "w"}]}`)
	case r.Method == http.MethodPost:
		s.did++
		var sent struct{ Statement string }
		_ = json.NewDecoder(r.Body).Decode(&sent)
		words := strings.Fields(sent.Statement)
		state := "SUCCEEDED"
		switch {
		case s.gone:
			state = "PENDING"
		case s.fails != "" && strings.HasPrefix(sent.Statement, s.fails):
			state = "FAILED"
		case words[1] == "SCHEMA":
			s.schema = strings.Split(sent.Statement, "'")[1]
		case words[0] == "CREATE" && s.tables[words[2]] != "":
			state = "FAILED"
		case words[0] == "CREATE":
			s.tables[words[2]] = "0"
		case words[0] == "INSERT":
			s.tables[words[2]] = "9"
		}
		answer(map[string]any{"statement_id": "s", "status": map[string]any{"state": state, "error": map[string]string{"message": "no space"}}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestSampleData(t *testing.T) {
	var s *shop
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.ServeHTTP(w, r) }))
	defer srv.Close()
	empty := func() { s = &shop{tables: map[string]string{}, shared: map[string]string{}} }
	fill := func(want string) {
		t.Helper()
		var said strings.Builder
		if err := (sampler{srv.URL, "secret", &said}).fill(t.Context()); err != nil {
			said.WriteString(err.Error())
		}
		if !strings.Contains(said.String(), want) {
			t.Fatalf("it said %q, want %q", said.String(), want)
		}
	}
	// again fills it once more, which may change nothing.
	again := func(want string) {
		t.Helper()
		did, shared := s.did, len(s.shared)
		fill(want)
		if s.did != did || len(s.shared) != shared {
			t.Error("it changed what was there")
		}
	}

	empty()
	fill("Done.")
	if len(s.tables) != 3 || s.tables["main.bike_shop.products"] != "9" || s.tables["main.bike_shop.customers"] != "9" || s.tables["main.bike_shop.orders"] != "9" {
		t.Errorf("the tables have %v", s.tables)
	}
	if !strings.HasPrefix(s.note, "/Shared/Bike shop sales\n# Databricks notebook source\n") || !strings.Contains(s.shared["notebook"], `"CAN_RUN"`) {
		t.Errorf("the notebook is %q, and everyone has %q", s.note, s.shared["notebook"])
	}
	if len(s.shared) != 5 || s.shared["main.bike_shop"] != "USE_SCHEMA" || s.shared["main.bike_shop.orders"] != "SELECT" {
		t.Errorf("everyone has %v", s.shared)
	}
	delete(s.shared, "main.bike_shop.orders") // an administrator took it back
	again("there already")
	s.schema = "Our real shop"
	again("There is another")

	empty() // someone has one of that name
	s.note = "theirs"
	fill("wasn't added")
	if s.note != "theirs" || s.shared["notebook"] != "" {
		t.Error("it changed or shared someone else's notebook")
	}

	empty() // it can't be added
	s.full = true
	fill("no space")
	again("stopped halfway")

	empty()
	s.fails = "INSERT INTO main.bike_shop.customers"
	fill("no space")
	s.fails = ""
	delete(s.shared, "main.bike_shop.products")
	again("DROP SCHEMA main.bike_shop CASCADE")

	empty() // someone makes a table of the same name just then
	s.tables["main.bike_shop.orders"] = "private"
	fill("ended as")
	if s.shared["main.bike_shop.orders"] != "" || s.tables["main.bike_shop.orders"] != "private" {
		t.Error("it changed or shared someone else's table")
	}

	empty()
	s.gone = true
	fill("a statement is gone")
}

func TestSampleDataNeedsAnAdministrator(t *testing.T) {
	t.Setenv("DATAWELL_DATABASE_URL", storetest.URL(t))
	t.Setenv("DATAWELL_ADDR", "127.0.0.1:1")
	db, err := openStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, u := range []auth.User{{Email: "ada@example.com", DisplayName: "Ada", Administrator: true}, {Email: "ben@example.com", DisplayName: "Ben"}} {
		if _, err := auth.AddUser(t.Context(), db, u, "correct horse battery"); err != nil {
			t.Fatal(err)
		}
	}
	for email, want := range map[string]string{"ben@example.com": "no administrator", "": "no administrator", "ada@example.com": "Is it running?"} {
		if err := addSampleData(t.Context(), []string{"-email", email}, io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("for %q: %v, want %q", email, err, want)
		}
	}
	var tokens int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM api_tokens").Scan(&tokens); err != nil || tokens != 0 {
		t.Errorf("%d tokens are left, %v", tokens, err)
	}
}
