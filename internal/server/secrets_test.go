package server

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/occupysaas/datawell/internal/api/compatible"
)

const secretPath = "/api/2.0/secrets/"

func TestWhoMayUseSecrets(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.addUser("noam@example.com", "Noam Okafor", false)
	withWebhooks(s)
	ada, mei, noam := s.signIn("ada@example.com"), s.signIn("mei@example.com"), s.signIn("noam@example.com")
	robot, _, application := s.robot(ada)

	// Making a scope needs the right to create clusters.
	mei.want(403, "POST", secretPath+"scopes/create", `{"scope":"Sales"}`)
	s.exec("INSERT INTO entitlements (name, user_id) SELECT 'allow-cluster-create', user_id FROM users WHERE email = 'mei@example.com'")
	mei.want(200, "POST", secretPath+"scopes/create", `{"scope":"Sales"}`)
	if got := mei.want(400, "POST", secretPath+"scopes/create", `{"scope":"sALES"}`).at("error_code"); got != "RESOURCE_ALREADY_EXISTS" {
		t.Errorf("a name that is taken gives %v", got)
	}
	mei.want(200, "POST", secretPath+"put", `{"scope":"sales","key":"Salt","string_value":"TOPSECRET ü"}`)

	// What someone with each level may do. The answers for a stranger are those for a scope that isn't there.
	type try struct{ need, method, path, body string }
	tries := []try{
		{"READ", "GET", "get?scope=Sales&key=salt", ""},
		{"READ", "GET", "list?scope=SALES", ""},
		{"WRITE", "POST", "put", `{"scope":"Sales","key":"other","string_value":"x"}`},
		{"WRITE", "POST", "delete", `{"scope":"Sales","key":"other"}`},
		{"MANAGE", "GET", "acls/list?scope=Sales", ""},
		{"MANAGE", "GET", "acls/get?scope=Sales&principal=mei@example.com", ""},
		{"MANAGE", "POST", "acls/put", `{"scope":"Sales","principal":"users","permission":"READ"}`},
		{"MANAGE", "POST", "acls/delete", `{"scope":"Sales","principal":"users"}`},
	}
	ranks := map[string]int{"": 0, "READ": 1, "WRITE": 2, "MANAGE": 3}
	all := func(name string, c *client, has string) {
		t.Helper()
		for _, one := range tries {
			status := 200
			switch {
			case ranks[has] == 0:
				status = 404
			case ranks[has] < ranks[one.need]:
				status = 403
			}
			got := c.want(status, one.method, secretPath+one.path, one.body)
			if status == 404 {
				nowhere := c.want(404, one.method, secretPath+strings.Replace(one.path, "Sales", "none", 1), strings.Replace(one.body, "Sales", "none", 1))
				if got.at("message") != nowhere.at("message") {
					t.Errorf("%s learns from %s that the scope is there", name, one.path)
				}
			}
		}
		scopes := c.want(200, "GET", secretPath+"scopes/list", "")
		strict[compatible.WorkspaceListScopesResponse](scopes)
		if seen := len(scopes.at("scopes").([]any)) == 1; seen != (ranks[has] > 0) {
			t.Errorf("%s with %q sees the scope: %v", name, has, seen)
		}
	}
	all("the maker", mei, "MANAGE")
	all("an administrator", ada, "MANAGE")
	for _, one := range []struct {
		name, principal string
		c               *client
	}{{"a person", "NOAM@example.com", noam}, {"a service account", application, robot}} {
		all(one.name, one.c, "")
		for _, level := range []string{"READ", "WRITE", "MANAGE"} {
			mei.want(200, "POST", secretPath+"acls/put", fmt.Sprintf(`{"scope":"Sales","principal":%q,"permission":%q}`, one.principal, level))
			all(one.name, one.c, level)
			got := mei.want(200, "GET", secretPath+"acls/get?scope=Sales&principal="+one.principal, "")
			strict[compatible.WorkspaceAclItem](got)
			if got.at("permission") != level {
				t.Errorf("%s has %v, not %s", one.name, got.body, level)
			}
		}
		mei.want(200, "POST", secretPath+"acls/delete", fmt.Sprintf(`{"scope":"Sales","principal":%q}`, one.principal))
		all(one.name, one.c, "")
	}
	// Through a group, and only while the account is on.
	mei.want(200, "POST", secretPath+"acls/put", `{"scope":"Sales","principal":"users","permission":"READ"}`)
	got := noam.want(200, "GET", secretPath+"get?scope=Sales&key=salt", "")
	strict[compatible.WorkspaceGetSecretResponse](got)
	if got.at("key") != "Salt" {
		t.Errorf("key = %v, not as it was saved", got.at("key"))
	}
	if value, _ := base64.StdEncoding.DecodeString(got.at("value").(string)); string(value) != "TOPSECRET ü" {
		t.Errorf("value = %q", value)
	}
	list := noam.want(200, "GET", secretPath+"list?scope=Sales", "")
	strict[compatible.WorkspaceListSecretsResponse](list)
	if list.at("secrets", 0, "key") != "Salt" || len(list.at("secrets").([]any)) != 1 {
		t.Errorf("list = %v", list.body)
	}
	strict[compatible.WorkspaceListAclsResponse](mei.want(200, "GET", secretPath+"acls/list?scope=Sales", ""))

	// The general operations for permissions have other levels, so they don't reach scopes.
	id := s.one("SELECT scope_id::text FROM secret_scopes")
	ada.want(404, "GET", "/api/2.0/permissions/secret-scopes/"+id, "")
	ada.want(404, "PATCH", "/api/2.0/permissions/secret-scopes/"+id, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"MANAGE"}]}`)
	ada.want(404, "DELETE", "/datawell/1/sharing/secret-scopes/"+id+"?userName=mei@example.com", "")

	s.exec("UPDATE users SET active = false WHERE email = 'noam@example.com'")
	noam.want(401, "GET", secretPath+"get?scope=Sales&key=salt", "")

	mei.want(200, "POST", secretPath+"scopes/delete", `{"scope":"Sales"}`)
	for _, left := range []string{"secrets", "secret_scopes", "objects WHERE kind = 'secret-scopes'", "object_grants WHERE kind = 'secret-scopes'"} {
		if n := s.count("SELECT count(*) FROM " + left); n != 0 {
			t.Errorf("%d left in %s", n, left)
		}
	}
	// A new scope with the old name starts without the old rights.
	mei.want(200, "POST", secretPath+"scopes/create", `{"scope":"Sales","initial_manage_principal":"users"}`)
	robot.want(200, "GET", secretPath+"acls/list?scope=Sales", "")
}

func TestSecretsAreStoredEncrypted(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	plain := s.signIn("ada@example.com")
	plain.want(200, "POST", secretPath+"scopes/create", `{"scope":"a"}`)
	if got := plain.want(503, "POST", secretPath+"put", `{"scope":"a","key":"k","string_value":"v"}`).at("message"); !strings.Contains(got.(string), "DATAWELL_ENCRYPTION_KEY") {
		t.Errorf("without a key: %v", got)
	}
	withWebhooks(s)
	ada := s.signIn("ada@example.com")
	ada.want(200, "POST", secretPath+"scopes/create", `{"scope":"b"}`)
	put := func(scope, key, value string) {
		t.Helper()
		ada.want(200, "POST", secretPath+"put", fmt.Sprintf(`{"scope":%q,"key":%q,"string_value":%q}`, scope, key, value))
	}
	put("a", "one", "TOPSECRET1")
	put("a", "two", "TOPSECRET2")
	put("b", "one", "TOPSECRET3")
	put("a", "ONE", "TOPSECRET4") // the same one again
	read := func(status int, scope, key string) string {
		t.Helper()
		got := ada.want(status, "GET", secretPath+"get?scope="+scope+"&key="+key, "")
		if status != 200 {
			return ""
		}
		value, _ := base64.StdEncoding.DecodeString(got.at("value").(string))
		return string(value)
	}
	if got := read(200, "A", "one"); got != "TOPSECRET4" || s.count("SELECT count(*) FROM secrets") != 3 {
		t.Errorf("after a change, one = %q", got)
	}
	// Bytes that aren't text, and the largest value.
	raw := strings.Repeat("\x00\xff", 64<<10)
	ada.want(200, "POST", secretPath+"put", `{"scope":"b","key":"raw","bytes_value":"`+base64.StdEncoding.EncodeToString([]byte(raw))+`"}`)
	if read(200, "b", "raw") != raw {
		t.Error("bytes came back changed")
	}

	for _, table := range []string{"secrets", "secret_scopes", "audit_entries"} {
		all := s.one("SELECT coalesce(string_agg(x::text, ' '), '') FROM " + table + " x")
		if strings.Contains(all, "TOPSECRET") || strings.Contains(all, fmt.Sprintf("%x", "TOPSECRET")) {
			t.Errorf("%s has a value", table)
		}
	}
	for action, want := range map[string]int{"created": 6, "changed": 1, "read": 2} {
		if got := s.count("SELECT count(*) FROM audit_entries WHERE category = 'secrets' AND action = '" + action + "' AND actor_name = 'Ada Bello'"); got != want {
			t.Errorf("the history has %d times %s, not %d", got, action, want)
		}
	}

	// Whoever can write to the database can't put one value in the place of another.
	s.exec("UPDATE secrets SET value = (SELECT value FROM secrets JOIN secret_scopes c USING (scope_id) WHERE c.name = 'a' AND secrets.name = 'two') WHERE name = 'one'")
	read(503, "a", "one")
	read(503, "b", "one")
}

func TestSecretsRefuse(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	withWebhooks(s)
	ada := s.signIn("ada@example.com")
	ada.want(200, "POST", secretPath+"scopes/create", `{"scope":"a.b-c_d@e"}`)
	for _, body := range []string{
		`{}`, `{"scope":"a b"}`, `{"scope":"a/b"}`, `{"scope":"ü"}`, `{"scope":"` + strings.Repeat("a", 129) + `"}`, `{"scope":"a\nb"}`, `{"scope":"ab\n"}`,
		`{"scope":"x","scope_backend_type":"AZURE_KEYVAULT","backend_azure_keyvault":{"dns_name":"x","resource_id":"y"}}`,
		`{"scope":"x","initial_manage_principal":"mei@example.com"}`,
	} {
		ada.want(400, "POST", secretPath+"scopes/create", body)
	}
	for _, body := range []string{
		`"key":"k"`, `"key":"k","string_value":"a","bytes_value":"YQ=="`, `"key":"k","string_value":""`, `"key":"k","bytes_value":"?"`,
		`"key":"","string_value":"a"`, `"key":"a@b","string_value":"a"`, `"key":"k","string_value":"` + strings.Repeat("a", 128<<10+1) + `"`,
	} {
		ada.want(400, "POST", secretPath+"put", `{"scope":"a.b-c_d@e",`+body+`}`)
	}
	ada.want(404, "POST", secretPath+"delete", `{"scope":"a.b-c_d@e","key":"k"}`)
	ada.want(404, "GET", secretPath+"get?scope=a.b-c_d@e&key=k", "")
	ada.want(400, "POST", secretPath+"acls/put", `{"scope":"a.b-c_d@e","principal":"mei@example.com","permission":"CAN_READ"}`)
	ada.want(404, "POST", secretPath+"acls/put", `{"scope":"a.b-c_d@e","principal":"nobody@example.com","permission":"READ"}`)
	ada.want(404, "POST", secretPath+"acls/delete", `{"scope":"a.b-c_d@e","principal":"mei@example.com"}`)
	ada.want(404, "GET", secretPath+"acls/get?scope=a.b-c_d@e&principal=mei@example.com", "")

	limit := func(path, body string) {
		t.Helper()
		if got := ada.want(400, "POST", secretPath+path, body).at("error_code"); got != "RESOURCE_LIMIT_EXCEEDED" {
			t.Errorf("%s over the limit gives %v", path, got)
		}
	}
	s.exec("INSERT INTO secrets (scope_id, name, value) SELECT scope_id, 'k' || n, '' FROM secret_scopes, generate_series(1, 1000) n")
	limit("put", `{"scope":"a.b-c_d@e","key":"more","string_value":"a"}`)
	ada.want(200, "POST", secretPath+"put", `{"scope":"a.b-c_d@e","key":"k7","string_value":"a"}`)
	s.exec("INSERT INTO secret_scopes (name) SELECT 's' || n FROM generate_series(1, 999) n")
	limit("scopes/create", `{"scope":"more"}`)
}

func TestTheLastSaveHasTheLastTime(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	withWebhooks(s)
	ada := s.signIn("ada@example.com")
	ada.want(200, "POST", secretPath+"scopes/create", `{"scope":"a"}`)
	ada.want(200, "POST", secretPath+"put", `{"scope":"a","key":"k","string_value":"1"}`)
	// The next save begins, and has to wait. Its time is when it was its turn.
	tx, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), "SELECT FROM secret_scopes FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ada.want(200, "POST", secretPath+"put", `{"scope":"a","key":"k","string_value":"2"}`)
	}()
	for s.count("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND strpos(query, 'secret_scopes') > 0") == 0 {
		select {
		case <-done:
			t.Fatal("it didn't wait")
		default:
		}
	}
	turn := s.one("SELECT clock_timestamp()::text")
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-done
	if s.one("SELECT (updated_at > $1::text::timestamptz)::text FROM secrets", turn) != "true" {
		t.Error("the later save has an earlier time")
	}
}

func TestThePageOfSecrets(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	const page = "/datawell/1/secrets"
	ada, mei := s.signIn("ada@example.com"), s.signIn("mei@example.com")
	menu := func(c *client, want bool) {
		t.Helper()
		if got := c.want(200, "GET", "/datawell/1/session", "").at("secrets"); got != want {
			t.Errorf("the menu has secrets: %v", got)
		}
	}
	menu(ada, true)
	menu(mei, false)
	if got := mei.want(200, "GET", page, ""); got.at("mayAdd") != false || len(got.at("scopes").([]any)) != 0 {
		t.Errorf("Mei has %v", got.body)
	}
	ada.want(200, "POST", secretPath+"scopes/create", `{"scope":"Shop"}`)
	if got := ada.want(200, "GET", page+"/scope?name=shop", ""); got.at("ready") != false || len(got.at("secrets").([]any)) != 0 {
		t.Errorf("without a key it is %v", got.body)
	}
	withWebhooks(s)
	ada.want(200, "POST", secretPath+"put", `{"scope":"Shop","key":"salt","string_value":"TOPSECRET"}`)
	missing := fmt.Sprint(mei.want(404, "GET", page+"/scope?name=Shop", "").body)
	if got := fmt.Sprint(mei.want(404, "GET", page+"/scope?name=none", "").body); got != missing {
		t.Errorf("a stranger learns that it is there: %v, %v", missing, got)
	}
	ada.want(200, "POST", secretPath+"acls/put", `{"scope":"Shop","principal":"users","permission":"READ"}`)
	menu(mei, true)
	for _, one := range []struct {
		c      *client
		level  string
		access int
	}{{ada, "MANAGE", 2}, {mei, "READ", 0}} {
		list := one.c.want(200, "GET", page, "")
		if got := list.at("scopes", 0, "level"); got != one.level || list.at("scopes", 0, "secrets") != 1.0 || list.at("scopes", 0, "name") != "Shop" {
			t.Errorf("%s: the list is %v", one.level, list.body)
		}
		got := one.c.want(200, "GET", page+"/scope?name=SHOP", "")
		if got.at("name") != "Shop" || got.at("level") != one.level || got.at("ready") != true || got.at("secrets", 0, "key") != "salt" || got.at("secrets", 0, "updated") == nil {
			t.Errorf("%s: it is %v", one.level, got.body)
		}
		who, _ := got.at("access").([]any)
		if len(who) != one.access {
			t.Errorf("%s: access is %v", one.level, who)
		}
		if strings.Contains(fmt.Sprint(got.body, list.body), "TOPSECRET") {
			t.Error("the page gets a value")
		}
	}
	got := ada.want(200, "GET", page+"/scope?name=Shop", "")
	if got.at("access", 0, "principal") != "ada@example.com" || got.at("access", 0, "everyone") != false || got.at("access", 1, "everyone") != true || got.at("access", 1, "principal") != "users" {
		t.Errorf("access is %v", got.at("access"))
	}
}

func TestChangesOnThePageOfSecrets(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	withWebhooks(s)
	const page = "/datawell/1/secrets/"
	ada, mei := s.signIn("ada@example.com"), s.signIn("mei@example.com")
	s.exec("INSERT INTO entitlements (name, user_id) SELECT 'allow-cluster-create', user_id FROM users WHERE email = 'mei@example.com'")
	for _, name := range []string{"team", ".."} { // the second is a valid name too
		mei.want(200, "POST", secretPath+"scopes/create", `{"scope":"`+name+`"}`)
	}
	mei.want(200, "GET", page+"scope?name=..", "")

	// Two people who add the same name don't replace each other's value.
	mei.want(204, "POST", page+"secret", `{"scope":"team","key":"k","value":"first"}`)
	ada.want(409, "POST", page+"secret", `{"scope":"team","key":"K","value":"second"}`)
	if got := mei.want(200, "GET", secretPath+"get?scope=team&key=k", "").at("value"); got != base64.StdEncoding.EncodeToString([]byte("first")) {
		t.Errorf("the value is %v", got)
	}
	// Everyone is a group, and isn't meant by a name in the field for a person.
	mei.want(400, "PUT", page+"access", `{"scope":"team","principal":"users","group":false,"level":"READ"}`)
	mei.want(400, "PUT", page+"access", `{"scope":"team","principal":"mei@example.com","group":true,"level":"READ"}`)
	mei.want(400, "PUT", page+"access", `{"scope":"team","principal":"users","group":true,"level":"ALL"}`)
	for _, level := range []string{"", `,"level":null`, `,"level":""`} { // nothing ends by leaving something out
		mei.want(400, "PUT", page+"access", `{"scope":"team","principal":"mei@example.com","group":false`+level+`}`)
	}
	mei.want(404, "PUT", page+"access", `{"scope":"none","principal":"users","group":true,"level":"READ"}`)
	// Nobody locks themself out, directly or through a group. An administrator can't be.
	mei.want(409, "PUT", page+"access", `{"scope":"team","principal":"mei@example.com","group":false,"level":"READ"}`)
	mei.want(409, "PUT", page+"access", `{"scope":"team","principal":"mei@example.com","group":false,"level":"NONE"}`)
	mei.want(204, "PUT", page+"access", `{"scope":"team","principal":"users","group":true,"level":"MANAGE"}`)
	mei.want(204, "PUT", page+"access", `{"scope":"team","principal":"mei@example.com","group":false,"level":"NONE"}`)
	mei.want(409, "PUT", page+"access", `{"scope":"team","principal":"users","group":true,"level":"NONE"}`)
	mei.want(409, "PUT", page+"access", `{"scope":"team","principal":"users","group":true,"level":"WRITE"}`)
	mei.want(200, "GET", secretPath+"acls/list?scope=team", "")
	ada.want(204, "PUT", page+"access", `{"scope":"team","principal":"users","group":true,"level":"READ"}`)
	mei.want(403, "PUT", page+"access", `{"scope":"team","principal":"mei@example.com","group":false,"level":"MANAGE"}`)
	mei.want(403, "POST", page+"secret", `{"scope":"team","key":"other","value":"x"}`)
	ada.want(204, "PUT", page+"access", `{"scope":"team","principal":"users","group":true,"level":"NONE"}`)
	mei.want(404, "POST", page+"secret", `{"scope":"team","key":"other","value":"x"}`)
	mei.want(404, "PUT", page+"access", `{"scope":"team","principal":"users","group":true,"level":"READ"}`)
}
