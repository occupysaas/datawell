package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/notifications"
	"github.com/occupysaas/datawell/internal/outbound"
	"github.com/occupysaas/datawell/internal/sealed"
)

const destinationPath = "/api/2.0/notification-destinations"

func withWebhooks(s *site, networks ...netip.Prefix) {
	s.t.Helper()
	key, err := sealed.Read(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		s.t.Fatal(err)
	}
	handler, err := New(Config{App: fstest.MapFS{}, DB: s.db, Notifications: &notifications.Service{DB: s.db, Key: key, Networks: outbound.Networks(networks)}})
	if err != nil {
		s.t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	s.t.Cleanup(srv.Close)
	s.url = srv.URL
}

func TestNotificationDestinations(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	withWebhooks(s)
	ada, mei := s.signIn("ada@example.com"), s.signIn("mei@example.com")
	robot, _, _ := s.robot(ada)
	ids := map[string]string{}
	for kind, config := range map[string]string{
		"EMAIL":   `{"email":{"addresses":["Team@example.com","team@example.com","mei@example.com"]}}`,
		"SLACK":   `{"slack":{"url":"https://hooks.example.com/TOPSECRET"}}`,
		"WEBHOOK": `{"generic_webhook":{"url":"https://hooks.example.com/TOPSECRET","username":"SECRETNAME","password":"SECRETPASS"}}`,
	} {
		made := ada.want(200, "POST", destinationPath, `{"display_name":"Night `+kind+`","config":`+config+`}`)
		strict[compatible.SettingsNotificationDestination](made)
		if made.at("destination_type") != kind {
			t.Errorf("type = %v, want %s", made.at("destination_type"), kind)
		}
		ids[kind] = made.at("id").(string)
	}
	// Administrators see what is set, and nobody sees the secrets.
	for kind, want := range map[string]string{
		"EMAIL":   `{"email":{"addresses":["team@example.com","mei@example.com"]}}`,
		"SLACK":   `{"slack":{"url_set":true}}`,
		"WEBHOOK": `{"generic_webhook":{"password_set":true,"url_set":true,"username_set":true}}`,
	} {
		got, _ := json.Marshal(ada.want(200, "GET", destinationPath+"/"+ids[kind], "").at("config"))
		if string(got) != want {
			t.Errorf("%s = %s, want %s", kind, got, want)
		}
		for name, c := range map[string]*client{"a person": mei, "a service account": robot} {
			if seen := c.want(200, "GET", destinationPath+"/"+ids[kind], ""); seen.at("config") != nil || seen.at("display_name") != "Night "+kind {
				t.Errorf("%s sees %v", name, seen.body)
			}
		}
	}
	// A name in the history can't give an address away either.
	ada.want(200, "PATCH", destinationPath+"/"+ids["SLACK"], `{"display_name":"https://hooks.example.com/TOPSECRET"}`)
	ada.want(200, "PATCH", destinationPath+"/"+ids["SLACK"], `{"display_name":"Alarms"}`)
	for _, table := range []string{"notification_destinations", "audit_entries"} {
		all := s.one("SELECT coalesce(string_agg(x::text, ' '), '') FROM " + table + " x")
		for _, secret := range []string{"TOPSECRET", "SECRETNAME", "SECRETPASS"} {
			if strings.Contains(all, secret) {
				t.Errorf("%s has %s", table, secret)
			}
		}
	}

	// A new address never keeps the old password.
	changed := ada.want(200, "PATCH", destinationPath+"/"+ids["WEBHOOK"], `{"config":{"generic_webhook":{"url":"https://other.example.com/x"}}}`)
	if changed.at("config", "generic_webhook", "password_set") != false || changed.at("display_name") != "Night WEBHOOK" {
		t.Errorf("changed = %v", changed.body)
	}
	ada.want(400, "PATCH", destinationPath+"/"+ids["WEBHOOK"], `{"config":{"slack":{"url":"https://other.example.com/x"}}}`)
	ada.want(400, "PATCH", destinationPath+"/"+ids["WEBHOOK"], `{}`)

	page := mei.want(200, "GET", destinationPath+"?page_size=2", "")
	strict[compatible.SettingsListNotificationDestinationsResponse](page)
	rest := mei.want(200, "GET", destinationPath+"?page_size=2&page_token="+page.at("next_page_token").(string), "")
	if a, b := len(page.at("results").([]any)), len(rest.at("results").([]any)); a != 2 || b != 1 || rest.at("next_page_token") != nil {
		t.Errorf("pages have %d and %d", a, b)
	}
	mei.want(400, "GET", destinationPath+"?page_token=x", "")

	for _, c := range []*client{mei, robot} {
		c.want(403, "PATCH", destinationPath+"/"+ids["EMAIL"], `{"display_name":"x"}`)
		c.want(403, "DELETE", destinationPath+"/"+ids["EMAIL"], "")
	}
	// Deleting a list also drops what waited only for it.
	s.one(`WITH added AS (INSERT INTO notifications (address, direct, through, event, job_id, run_id, job_name, happened_at, run_path, job_path)
		SELECT 'team@example.com', direct, ARRAY['` + ids["EMAIL"] + `']::uuid[], 'jobs.on_start', 1, 1, 'x', now(), '', '' FROM unnest(ARRAY[true, false]) direct RETURNING 1)
		SELECT count(*)::text FROM added`)
	ada.want(200, "DELETE", destinationPath+"/"+ids["EMAIL"], "")
	equal(t, "waiting", s.one("SELECT string_agg(direct::text, ',') FROM notifications"), "true")
	ada.want(404, "DELETE", destinationPath+"/"+ids["EMAIL"], "")
	ada.want(404, "GET", destinationPath+"/"+ids["EMAIL"], "")

	s.deactivate(s.mei)
	for _, op := range [][2]string{{"GET", ""}, {"POST", ""}, {"GET", "/" + ids["SLACK"]}, {"PATCH", "/" + ids["SLACK"]}, {"DELETE", "/" + ids["SLACK"]}} {
		mei.want(401, op[0], destinationPath+op[1], "{}")
	}
}

func TestDestinationsThatAreRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	try := func(c *client, config string) string {
		t.Helper()
		return c.want(400, "POST", destinationPath, `{"display_name":"x","config":`+config+`}`).at("message").(string)
	}
	// Without a key there are no webhooks, but email still works.
	ada := s.signIn("ada@example.com")
	if got := try(ada, `{"slack":{"url":"https://hooks.example.com/abc"}}`); !strings.Contains(got, "DATAWELL_ENCRYPTION_KEY") {
		t.Errorf("without a key: %s", got)
	}
	ada.want(200, "POST", destinationPath, `{"display_name":"x","config":{"email":{"addresses":["mei@example.com"]}}}`)

	withWebhooks(s)
	ada = s.signIn("ada@example.com")
	for _, config := range []string{
		`null`, `{}`, `{"email":{}}`, `{"email":{"addresses":["Mei <mei@example.com>"]}}`, `{"email":{"addresses":["mei"]}}`,
		`{"slack":{}}`, `{"slack":{"url":"https://a.example.com"},"email":{"addresses":["mei@example.com"]}}`,
		`{"slack":{"url":"https://a.example.com","oauth_token":"x","channel_id":"y"}}`,
		`{"generic_webhook":{"url":"https://a.example.com","username":"x"}}`, `{"pagerduty":{"integration_key":"x"}}`,
	} {
		try(ada, config)
	}
	for _, address := range []string{"http://a.example.com/HIDDEN", "ftp://a.example.com/HIDDEN", "https:///HIDDEN", "https://x:HIDDEN@a.example.com", "https://a.example.com/#HIDDEN", "HIDDEN"} {
		if got := try(ada, fmt.Sprintf(`{"generic_webhook":{"url":%q}}`, address)); strings.Contains(got, "HIDDEN") {
			t.Errorf("the answer repeats the address: %s", got)
		}
	}
	for _, name := range []string{"", " ", "a\\nb", strings.Repeat("x", 256)} {
		ada.want(400, "POST", destinationPath, `{"display_name":"`+name+`","config":{"email":{"addresses":["mei@example.com"]}}}`)
	}
	withWebhooks(s, netip.MustParsePrefix("10.1.0.0/16"))
	ada = s.signIn("ada@example.com")
	ada.want(200, "POST", destinationPath, `{"display_name":"x","config":{"generic_webhook":{"url":"http://whisperwell.internal/hook"}}}`)
}
