package server

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/occupysaas/datawell/internal/libraries"
	"github.com/occupysaas/datawell/internal/sealed"
)

const librarySettings = "/datawell/1/library-settings"

func (c *client) librarySettings(status int, change map[string]any) reply {
	c.site.t.Helper()
	if change["revision"] == nil {
		change["revision"] = c.want(200, "GET", librarySettings, "").at("revision")
	}
	return c.want(status, "PUT", librarySettings, libraryChange(change))
}

func libraryChange(change map[string]any) string {
	all := map[string]any{"url": "", "hosts": []string{}, "minAgeDays": 7, "onlyApproved": false, "approved": []string{},
		"refuseMarked": false, "accepted": []string{}, "keepSignIn": true, "revision": ""}
	maps.Copy(all, change)
	out, err := json.Marshal(all)
	if err != nil {
		panic(err)
	}
	return string(out)
}

func TestLibrarySettings(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	s.mei.want(403, "GET", librarySettings, "")
	s.mei.want(403, "PUT", librarySettings, libraryChange(nil))
	if got := s.ada.want(200, "GET", librarySettings, "").text(); !strings.Contains(got, `"minAgeDays":7`) || !strings.Contains(got, `"ready":true`) {
		t.Errorf("the settings begin as %s", got)
	}
	for field, change := range map[string]map[string]any{
		"http":      {"url": "http://mirror.example.com/simple"},
		"password":  {"url": "https://ada:secret@mirror.example.com/simple"},
		"query":     {"url": "https://mirror.example.com/simple?key=1"},
		"host":      {"url": "https:///simple"},
		"hosts":     {"url": "https://mirror.example.com", "hosts": []string{"https://files.example.com"}},
		"port":      {"url": "https://mirror.example.com", "hosts": []string{"files.example.com:99999"}},
		"age":       {"minAgeDays": -1},
		"version":   {"approved": []string{"lamp==1"}},
		"accepted":  {"accepted": []string{"../lamp"}},
		"PyPI":      {"url": "https://PyPI.org:0443/simple"},
		"PyPI too":  {"url": "https://mirror.example.com", "hosts": []string{"files.pythonhosted.org"}},
		"one":       {"url": "https://mirror.example.com", "username": "ada"},
		"no key":    {"url": "https://mirror.example.com", "username": "ada", "password": "secret"},
		"with PyPI": {"username": "ada", "password": "secret"},
	} {
		if got := s.ada.librarySettings(400, change); strings.Contains(got.text(), "secret") {
			t.Errorf("%s: the answer repeats the password: %s", field, got.text())
		}
	}

	s.ada.librarySettings(204, map[string]any{
		"url": " https://Mirror.example.com:000443/simple/ ", "hosts": []string{"Files.example.com", "files.example.com:443", "b.example.com:8443"},
		"onlyApproved": true, "approved": []string{"Big_Lamp", "big-lamp", "oil"}, "refuseMarked": true, "accepted": []string{"oil"},
	})
	got := s.ada.want(200, "GET", librarySettings, "").text()
	for _, want := range []string{`"url":"https://mirror.example.com/simple"`, `"hosts":["b.example.com:8443","files.example.com:443"]`,
		`"approved":["big-lamp","oil"]`, `"accepted":["oil"]`, `"onlyApproved":true`, `"refuseMarked":true`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s isn't in %s", want, got)
		}
	}

	// They count for what people install.
	id := s.mei.cluster("")
	s.mei.want(400, "POST", libraryPath+"install", pypi(id, "wick"))
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "big.lamp"))
	s.fill()
	s.want(id, "big-lamp INSTALLED")

	// Only what changes is in the history.
	var before, after int
	count := "SELECT count(*) FROM audit_entries WHERE category = 'libraries'"
	if err := s.db.QueryRow(t.Context(), count).Scan(&before); err != nil {
		t.Fatal(err)
	}
	s.ada.librarySettings(204, map[string]any{
		"url": "https://mirror.example.com/simple", "hosts": []string{"files.example.com", "b.example.com:8443"},
		"onlyApproved": true, "approved": []string{"big-lamp"}, "refuseMarked": true, "accepted": []string{"oil"},
	})
	if err := s.db.QueryRow(t.Context(), count).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before+1 {
		t.Errorf("one change to a name made %d entries", after-before)
	}
}

func TestTwoWhoChangeLibrarySettings(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	old := s.ada.want(200, "GET", librarySettings, "").at("revision")
	s.ada.librarySettings(204, map[string]any{"approved": []string{"lamp"}})
	s.ada.librarySettings(409, map[string]any{"revision": old, "onlyApproved": true})
	if got := s.ada.want(200, "GET", librarySettings, "").text(); !strings.Contains(got, `"approved":["lamp"]`) || strings.Contains(got, `"onlyApproved":true`) {
		t.Errorf("the settings are now %s", got)
	}
}

func TestThePasswordOfASource(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	key, err := sealed.Read(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))))
	if err != nil {
		t.Fatal(err)
	}
	l := &libraries.Service{DB: s.db, Fetcher: s.f, Key: key}
	handler, err := New(Config{App: fstest.MapFS{}, DB: s.db, Runner: s.p, Libraries: l})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s.url = srv.URL
	ada := s.signIn("ada@example.com")
	const mirror, other = "https://mirror.example.com/simple", "https://other.example.com/simple"
	secret := func() (has bool) {
		if err := s.db.QueryRow(t.Context(), "SELECT secret IS NOT NULL FROM library_settings").Scan(&has); err != nil {
			t.Fatal(err)
		}
		return has
	}

	ada.librarySettings(204, map[string]any{"url": mirror, "username": "ada", "password": "open sesame"})
	if got := ada.want(200, "GET", librarySettings, "").text(); !strings.Contains(got, `"signIn":true`) || strings.Contains(got, "sesame") {
		t.Errorf("the settings are %s", got)
	}
	var kept string
	if err := s.db.QueryRow(t.Context(), "SELECT encode(secret, 'escape') || (SELECT coalesce(string_agg(a::text, ' '), '') FROM audit_entries a) FROM library_settings").Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(kept, "sesame") {
		t.Error("the password is in the database as it was typed")
	}
	ada.librarySettings(204, map[string]any{"url": mirror + "/", "onlyApproved": true})
	if !secret() {
		t.Error("another setting took the password away")
	}
	// It never goes to another address.
	ada.librarySettings(400, map[string]any{"url": other})
	ada.librarySettings(204, map[string]any{"url": other, "keepSignIn": false})
	if secret() {
		t.Error("the password stayed with another address")
	}
}

func (r reply) text() string {
	out, err := json.Marshal(r.body)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(out)
}
