package server

import (
	"encoding/json"
	"strings"
	"testing"
)

const managedPath = "/datawell/1/notification-destination"

func TestManagedDestinations(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	ada, mei := s.signIn("ada@example.com"), s.signIn("mei@example.com")
	if ada.want(200, "GET", managedPath, "").at("webhooks") != false {
		t.Error("webhooks work without a key")
	}
	withWebhooks(s)
	ada, mei = s.signIn("ada@example.com"), s.signIn("mei@example.com")
	robot, _, _ := s.robot(ada)
	ids := map[string]string{}
	for name, config := range map[string]string{
		"beta":  `{"generic_webhook":{"url":"https://hooks.example.com/TOPSECRET","username":"SECRETNAME","password":"SECRETPASS"}}`,
		"Alpha": `{"email":{"addresses":["team@example.com","mei@example.com"]}}`,
		"gamma": `{"slack":{"url":"https://hooks.example.com/TOPSECRET"}}`,
	} {
		ids[name] = ada.want(200, "POST", destinationPath, `{"display_name":"`+name+`","config":`+config+`}`).at("id").(string)
	}
	page := ada.want(200, "GET", managedPath, "")
	got, _ := json.Marshal(page.at("values"))
	want := `[{"addresses":["team@example.com","mei@example.com"],"id":"` + ids["Alpha"] + `","name":"Alpha","signIn":false,"type":"EMAIL"},` +
		`{"addresses":[],"id":"` + ids["beta"] + `","name":"beta","signIn":true,"type":"WEBHOOK"},` +
		`{"addresses":[],"id":"` + ids["gamma"] + `","name":"gamma","signIn":false,"type":"SLACK"}]`
	if string(got) != want || page.at("webhooks") != true {
		t.Errorf("page = %s, want %s", got, want)
	}
	second := ada.want(200, "GET", managedPath+"?startAt=1&maxResults=1", "")
	if values := second.at("values").([]any); len(values) != 1 || values[0].(map[string]any)["name"] != "beta" || second.at("total") != 3.0 {
		t.Errorf("second page = %v", second.body)
	}
	ada.want(400, "GET", managedPath+"?startAt=x", "")

	// A test takes the place of one that waits, and is one message for each address.
	for range 2 {
		ada.want(202, "POST", managedPath+"/"+ids["Alpha"]+"/test", "")
	}
	ada.want(202, "POST", managedPath+"/"+strings.ToUpper(ids["beta"])+"/test", "")
	equal(t, "waiting", s.one(`SELECT string_agg(coalesce(address, 'webhook'), ',' ORDER BY address) FROM notifications`), "mei@example.com,team@example.com,webhook")
	last := func(name string) (out map[string]any) {
		t.Helper()
		for _, v := range ada.want(200, "GET", managedPath, "").at("values").([]any) {
			if d := v.(map[string]any); d["name"] == name {
				out, _ = d["last"].(map[string]any)
			}
		}
		return out
	}
	if l := last("Alpha"); l["waiting"] != true || l["problem"] != "" {
		t.Errorf("last = %v", l)
	}
	if last("gamma") != nil {
		t.Error("a destination without messages has a last one")
	}
	// A test after a change goes to the new addresses only.
	ada.want(200, "PATCH", destinationPath+"/"+ids["Alpha"], `{"config":{"email":{"addresses":["mei@example.com","new@example.com"]}}}`)
	ada.want(202, "POST", managedPath+"/"+ids["Alpha"]+"/test", "")
	equal(t, "waiting", s.one(`SELECT string_agg(address, ',' ORDER BY address) FROM notifications`), "mei@example.com,new@example.com")
	// One address that fails is a problem of the whole list, until a newer message works.
	s.one(`WITH done AS (UPDATE notifications SET done_at = now(), problem = CASE address WHEN 'mei@example.com' THEN 'refused' ELSE '' END RETURNING 1) SELECT count(*)::text FROM done`)
	if l := last("Alpha"); l["waiting"] != false || l["problem"] != "refused" {
		t.Errorf("last = %v", l)
	}
	if l := last("beta"); l["waiting"] != false || l["problem"] != "" {
		t.Errorf("last = %v", l)
	}
	ada.want(202, "POST", managedPath+"/"+ids["Alpha"]+"/test", "")
	if l := last("Alpha"); l["waiting"] != true || l["problem"] != "" {
		t.Errorf("last = %v", l)
	}

	ada.want(404, "POST", managedPath+"/00000000-0000-0000-0000-000000000000/test", "")
	ada.want(404, "POST", managedPath+"/x/test", "")
	for _, c := range []*client{mei, robot} {
		c.want(403, "GET", managedPath, "")
		c.want(403, "POST", managedPath+"/"+ids["Alpha"]+"/test", "")
	}
	s.deactivate(s.mei)
	mei.want(401, "GET", managedPath, "")
	mei.want(401, "POST", managedPath+"/"+ids["Alpha"]+"/test", "")
}
