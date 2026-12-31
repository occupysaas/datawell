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

// site plays the server. It notes what it is asked to do, and fails the statement that
// starts with fails.
func site(t *testing.T, there bool, fails string) (sampler, *[]string) {
	var did []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("%s came without the token", r.URL.Path)
		}
		switch {
		case strings.Contains(r.URL.Path, "/schemas/"):
			if !there {
				w.WriteHeader(http.StatusNotFound)
			}
		case strings.HasSuffix(r.URL.Path, "/warehouses"):
			_, _ = io.WriteString(w, `{"warehouses": [{"id": "w"}]}`)
		case strings.Contains(r.URL.Path, "/permissions/"):
			did = append(did, "share "+r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
		case r.Method == http.MethodPost:
			var sent struct{ Statement string }
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				t.Error(err)
			}
			did = append(did, strings.Join(strings.Fields(sent.Statement)[:3], " "))
			state := "PENDING"
			if fails != "" && strings.HasPrefix(sent.Statement, fails) {
				state = "FAILED"
			}
			_, _ = io.WriteString(w, `{"statement_id": "s", "status": {"state": "`+state+`", "error": {"message": "no space"}}}`)
		default:
			_, _ = io.WriteString(w, `{"statement_id": "s", "status": {"state": "SUCCEEDED"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	return sampler{srv.URL, "secret", io.Discard}, &did
}

func TestSampleData(t *testing.T) {
	const made = "CREATE SCHEMA main.bike_shop"
	for _, tt := range []struct {
		name, fails, last, err string
		there                  bool
		count                  int
	}{
		{name: "new", last: "share main", count: 9},
		{name: "there already", there: true},
		{name: "no schema", fails: "CREATE SCHEMA", last: made, err: "no space", count: 1},
		{name: "undone after a failure", fails: "INSERT", last: "DROP SCHEMA main.bike_shop", err: "no space", count: 4},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, did := site(t, tt.there, tt.fails)
			err := s.fill(t.Context())
			if (err == nil) != (tt.err == "") || err != nil && !strings.Contains(err.Error(), tt.err) {
				t.Errorf("fill = %v, want %q", err, tt.err)
			}
			if len(*did) != tt.count || tt.count > 0 && ((*did)[0] != made || (*did)[tt.count-1] != tt.last) {
				t.Errorf("it did %q", *did)
			}
		})
	}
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
