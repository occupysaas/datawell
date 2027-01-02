package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
)

const scimPath = "/api/2.0/preview/scim/v2/"

// strict fails if an answer has a field that the contract doesn't have.
func strict[T any](r reply) {
	r.t.Helper()
	text, err := json.Marshal(r.body)
	if err != nil {
		r.t.Fatal(err)
	}
	var into T
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(&into); err != nil {
		r.t.Errorf("not in the contract: %v in %s", err, text)
	}
}

func (s *site) bearer(token any) *client {
	c := s.anonymous()
	c.header.Set("Authorization", "Bearer "+token.(string))
	return c
}

// robot is a service account with a token.
func (s *site) robot(admin *client) (c *client, id, application string) {
	s.t.Helper()
	made := admin.want(201, "POST", scimPath+"ServicePrincipals", `{"displayName":"Night load"}`)
	application = made.at("applicationId").(string)
	token := admin.want(200, "POST", "/api/2.0/token-management/on-behalf-of/tokens", fmt.Sprintf(`{"application_id":%q,"comment":"nightly"}`, application))
	strict[compatible.SettingsCreateOboTokenResponse](token)
	return s.bearer(token.at("token_value")), made.at("id").(string), application
}

// Whoever builds an operation of the compatible API adds it here. The rest answers 404.
var built = map[string]string{ // who may use it: everyone, admins, whoever may manage the object, or someone who may see it
	"GET /api/2.0/preview/scim/v2/Me": "everyone",
	"POST /api/2.0/token/create":      "everyone", "GET /api/2.0/token/list": "everyone", "POST /api/2.0/token/delete": "everyone",
	"POST /api/2.0/token-management/on-behalf-of/tokens": "admins", "GET /api/2.0/token-management/tokens": "admins",
	"GET /api/2.0/token-management/tokens/{token_id}": "admins", "DELETE /api/2.0/token-management/tokens/{token_id}": "admins",
	"GET /api/2.0/permissions/{request_object_type}/{request_object_id}":   "managers",
	"PUT /api/2.0/permissions/{request_object_type}/{request_object_id}":   "managers",
	"PATCH /api/2.0/permissions/{request_object_type}/{request_object_id}": "managers",
	"POST /api/2.1/clusters/create":                                        "admins",
	"GET /api/2.1/clusters/list":                                           "everyone", "GET /api/2.1/clusters/list-node-types": "everyone", "GET /api/2.1/clusters/spark-versions": "everyone",
	"POST /api/2.1/clusters/edit": "someone", "POST /api/2.1/clusters/update": "someone", "GET /api/2.1/clusters/get": "someone",
	"POST /api/2.1/clusters/events": "someone", "POST /api/2.1/clusters/start": "someone", "POST /api/2.1/clusters/restart": "someone",
	"GET /api/2.0/libraries/all-cluster-statuses": "everyone", "GET /api/2.0/libraries/cluster-status": "someone",
	"POST /api/2.0/libraries/install": "someone", "POST /api/2.0/libraries/uninstall": "someone",
	"POST /api/2.1/clusters/delete": "someone", "POST /api/2.1/clusters/permanent-delete": "someone",
	"GET /api/2.0/sql/warehouses": "everyone", "POST /api/2.0/sql/warehouses": "admins", "GET /api/2.0/sql/warehouses/{id}": "someone", "DELETE /api/2.0/sql/warehouses/{id}": "someone",
	"POST /api/2.0/sql/warehouses/{id}/edit": "someone", "POST /api/2.0/sql/warehouses/{id}/start": "someone", "POST /api/2.0/sql/warehouses/{id}/stop": "someone",
	"POST /api/2.0/sql/statements": "everyone", "GET /api/2.0/sql/statements/{statement_id}": "someone", "POST /api/2.0/sql/statements/{statement_id}/cancel": "someone",
	"GET /api/2.0/sql/statements/{statement_id}/result/chunks/{chunk_index}":              "someone",
	"GET /api/2.0/permissions/{request_object_type}/{request_object_id}/permissionLevels": "managers",
	"GET /api/2.0/sql/queries": "everyone", "POST /api/2.0/sql/queries": "everyone", "GET /api/2.0/sql/queries/{id}": "someone",
	"PATCH /api/2.0/sql/queries/{id}": "someone", "DELETE /api/2.0/sql/queries/{id}": "someone",
	"GET /api/2.0/notification-destinations": "everyone", "GET /api/2.0/notification-destinations/{id}": "everyone", "POST /api/2.0/notification-destinations": "admins",
	"PATCH /api/2.0/notification-destinations/{id}": "admins", "DELETE /api/2.0/notification-destinations/{id}": "admins",
	"GET /api/2.0/secrets/scopes/list": "everyone", "POST /api/2.0/secrets/scopes/create": "admins", "POST /api/2.0/secrets/scopes/delete": "someone",
	"GET /api/2.0/secrets/get": "someone", "GET /api/2.0/secrets/list": "someone", "POST /api/2.0/secrets/put": "someone", "POST /api/2.0/secrets/delete": "someone",
	"GET /api/2.0/secrets/acls/get": "someone", "GET /api/2.0/secrets/acls/list": "someone", "POST /api/2.0/secrets/acls/put": "someone", "POST /api/2.0/secrets/acls/delete": "someone",
	"POST /api/2.2/jobs/runs/repair": "someone",
	"POST /api/2.2/jobs/runs/submit": "everyone", "GET /api/2.2/jobs/runs/export": "someone",
	"POST /api/2.2/jobs/run-now": "someone", "GET /api/2.2/jobs/runs/get": "someone",
	"GET /api/2.2/jobs/runs/list": "everyone", "GET /api/2.2/jobs/runs/get-output": "someone",
	"POST /api/2.2/jobs/runs/cancel": "someone", "POST /api/2.2/jobs/runs/cancel-all": "someone", "POST /api/2.2/jobs/runs/delete": "someone",
	"POST /api/2.2/jobs/create": "everyone", "GET /api/2.2/jobs/list": "everyone", "GET /api/2.2/jobs/get": "someone",
	"POST /api/2.2/jobs/update": "someone", "POST /api/2.2/jobs/reset": "someone", "POST /api/2.2/jobs/delete": "someone",
	"POST /api/2.0/workspace/mkdirs": "everyone", "GET /api/2.0/workspace/list": "everyone",
	"GET /api/2.0/workspace/get-status": "everyone", "POST /api/2.0/workspace/import": "everyone",
	"GET /api/2.0/workspace/export": "everyone", "POST /api/2.0/workspace/delete": "everyone",
	"GET /api/2.1/unity-catalog/metastore_summary":            "everyone",
	"GET /api/2.1/unity-catalog/current-metastore-assignment": "everyone",
	"GET /api/2.1/unity-catalog/catalogs":                     "everyone",
	"POST /api/2.1/unity-catalog/catalogs":                    "everyone",
	"GET /api/2.1/unity-catalog/catalogs/{name}":              "everyone",
	"PATCH /api/2.1/unity-catalog/catalogs/{name}":            "everyone",
	"DELETE /api/2.1/unity-catalog/catalogs/{name}":           "everyone",
	"GET /api/2.1/unity-catalog/schemas":                      "everyone",
	"POST /api/2.1/unity-catalog/schemas":                     "everyone",
	"GET /api/2.1/unity-catalog/schemas/{full_name}":          "everyone",
	"PATCH /api/2.1/unity-catalog/schemas/{full_name}":        "everyone",
	"DELETE /api/2.1/unity-catalog/schemas/{full_name}":       "everyone",
	"GET /api/2.1/unity-catalog/tables":                       "everyone",
	"POST /api/2.1/unity-catalog/tables":                      "everyone",
	"GET /api/2.1/unity-catalog/tables/{full_name}":           "everyone",
	"PATCH /api/2.1/unity-catalog/tables/{full_name}":         "everyone",
	"DELETE /api/2.1/unity-catalog/tables/{full_name}":        "everyone",
	"GET /api/2.1/unity-catalog/tables/{full_name}/exists":    "everyone",
	"GET /api/2.1/unity-catalog/table-summaries":              "everyone",
	"POST /api/2.0/unity-catalog/temporary-table-credentials": "everyone",

	"GET /api/2.1/unity-catalog/permissions/{securable_type}/{full_name}":           "everyone",
	"PATCH /api/2.1/unity-catalog/permissions/{securable_type}/{full_name}":         "everyone",
	"GET /api/2.1/unity-catalog/effective-permissions/{securable_type}/{full_name}": "everyone",
}

func init() {
	for _, kind := range []string{"Users", "Groups", "ServicePrincipals"} {
		built["GET "+scimPath+kind], built["POST "+scimPath+kind] = "admins", "admins"
		for _, method := range []string{"GET", "PUT", "PATCH", "DELETE"} {
			built[method+" "+scimPath+kind+"/{id}"] = "admins"
		}
	}
}

func TestWhoMayUseCompatibleOperations(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../api/compatible.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal(data, &contract); err != nil {
		t.Fatal(err)
	}
	s, ada, mei, _, _ := newPeopleSite(t)
	robot, _, _ := s.robot(ada)
	stranger, wrong := s.anonymous(), s.bearer("datawell_wrong")
	seen := 0
	for path, methods := range contract.Paths {
		for method := range methods {
			method = strings.ToUpper(method)
			who, ok := built[method+" "+path]
			address := strings.NewReplacer("{request_object_type}", "authorization", "{request_object_id}", "tokens", "{id}", s.ada, "{token_id}", "1", "{name}", "main", "{full_name}", "main.sales.orders").Replace(path)
			if !ok {
				if got := ada.want(404, method, address, "{}").at("error_code"); got != "ENDPOINT_NOT_FOUND" {
					t.Errorf("%s %s says %v", method, path, got)
				}
				continue
			}
			seen++
			s.exec("DELETE FROM sign_in_attempts") // so many wrong tokens would be refused
			stranger.want(401, method, address, "{}")
			wrong.want(401, method, address, "{}")
			if who == "someone" {
				mei.want(404, method, address, "{}")
				robot.want(404, method, address, "{}")
			} else if who != "everyone" {
				mei.want(403, method, address, "{}")
				robot.want(403, method, address, "{}")
			}
		}
	}
	if seen != len(built) {
		t.Errorf("found %d of the %d operations listed here in the contract", seen, len(built))
	}
}

func TestErrorsInTheCompatibleFormat(t *testing.T) {
	t.Parallel()
	s, ada, _, _, _ := newPeopleSite(t)
	strict[compatible.Error](s.anonymous().want(401, "GET", "/api/2.0/token/list", ""))
	if got := ada.want(404, "GET", "/api/2.0/permissions/jobs/7", "").at("error_code"); got != "RESOURCE_DOES_NOT_EXIST" {
		t.Errorf("code = %v", got)
	}
	standard := ada.want(404, "GET", scimPath+"Users/999", "")
	if standard.at("status") != "404" || standard.at("schemas", 0) != "urn:ietf:params:scim:api:messages:2.0:Error" {
		t.Errorf("answer = %v", standard.body)
	}
}

func TestMe(t *testing.T) {
	t.Parallel()
	s, ada, mei, _, _ := newPeopleSite(t)
	me := mei.want(200, "GET", scimPath+"Me", "")
	strict[compatible.IamUser](me)
	if me.at("id") != s.mei || me.at("userName") != "mei@example.com" || me.texts(me.at("groups"), "display") != "users" {
		t.Errorf("me = %v", me.body)
	}
	if got := ada.want(200, "GET", scimPath+"Me", ""); got.texts(got.at("groups"), "display") != "admins, users" {
		t.Errorf("groups = %v", got.at("groups"))
	}
	robot, id, application := s.robot(ada)
	if got := robot.want(200, "GET", scimPath+"Me", ""); got.at("id") != id || got.at("userName") != application {
		t.Errorf("a service account is %v", got.body)
	}
	if got := mei.want(200, "GET", scimPath+"Me?attributes=userName", "").body.(map[string]any); len(got) != 3 {
		t.Errorf("chosen attributes = %v", got)
	}
}

func TestPeopleOverTheCompatibleAPI(t *testing.T) {
	t.Parallel()
	s, ada, _, _, _ := newPeopleSite(t)
	made := ada.want(201, "POST", scimPath+"Users", `{"userName":"Zoe@example.com","name":{"givenName":"Zoe","familyName":"Lang"},"externalId":"x-1","entitlements":[{"value":"allow-cluster-create"}],"groups":[{"value":"1"}]}`)
	strict[compatible.IamUser](made)
	id := made.at("id").(string)
	if made.at("displayName") != "Zoe Lang" || made.at("userName") != "zoe@example.com" || made.at("active") != true || made.at("entitlements", 0, "value") != "allow-cluster-create" {
		t.Errorf("made = %v", made.body)
	}
	ada.want(409, "POST", scimPath+"Users", `{"userName":"zoe@example.com"}`)
	ada.want(400, "POST", scimPath+"Users", `{"userName":"zoe"}`)

	for filter, want := range map[string]string{
		`userName eq "ZOE@example.com"`: "Zoe Lang", `displayName co "a"`: "Ada Bello, Mei Tanaka, Noam Levy, Zoe Lang",
		`userName sw "mei"`: "Mei Tanaka", `externalId eq "x-1"`: "Zoe Lang", `displayName eq "x' OR '1'='1"`: "",
	} {
		list := ada.want(200, "GET", scimPath+"Users?filter="+escape(filter), "")
		strict[compatible.IamListUsersResponse](list)
		if got := list.texts(list.at("Resources"), "displayName"); got != want {
			t.Errorf("%s finds %q, want %q", filter, got, want)
		}
	}
	for _, filter := range []string{`password_hash sw "a"`, `userName eq "a" or userName eq "b"`, `userName gt "a"`} {
		ada.want(400, "GET", scimPath+"Users?filter="+escape(filter), "")
	}
	page := ada.want(200, "GET", scimPath+"Users?startIndex=2&count=2&sortBy=displayName&sortOrder=descending", "")
	if page.texts(page.at("Resources"), "displayName") != "Noam Levy, Mei Tanaka" || number(page.at("totalResults")) != "4" {
		t.Errorf("page = %v", page.body)
	}

	path := scimPath + "Users/" + id
	ada.want(200, "PATCH", path, `{"Operations":[{"op":"Replace","path":"displayName","value":"Zoe L."},{"op":"remove","path":"entitlements[value eq \"allow-cluster-create\"]"},{"op":"add","value":{"externalId":"x-2"}}]}`)
	got := ada.want(200, "GET", path, "")
	if got.at("displayName") != "Zoe L." || got.at("externalId") != "x-2" || len(got.at("entitlements").([]any)) != 0 {
		t.Errorf("after a patch: %v", got.body)
	}
	for _, operation := range []string{
		`{"op":"replace","path":"administrator","value":true}`, `{"op":"replace","path":"userName","value":"ada@example.com"}`,
		`{"op":"add","path":"entitlements","value":[{"value":"account-admin"}]}`, `{"op":"move","path":"displayName","value":"x"}`, `{"op":"add","value":"x"}`,
	} {
		ada.want(400, "PATCH", path, `{"Operations":[`+operation+`]}`)
	}
	ada.want(400, "PUT", path, `{"userName":"other@example.com"}`)
	ada.want(200, "PUT", path, `{"userName":"zoe@example.com","displayName":"Zoe","entitlements":[{"value":"workspace-access"}]}`)

	// Removed people are gone from the API, and can come back without what they had.
	ada.want(204, "DELETE", path, "")
	ada.want(404, "GET", path, "")
	ada.want(404, "PATCH", path, `{"Operations":[{"op":"replace","path":"active","value":true}]}`)
	ada.want(404, "PUT", "/datawell/1/people/"+id, `{"active":true}`)
	again := ada.want(201, "POST", scimPath+"Users", `{"userName":"zoe@example.com","displayName":"Zoe again"}`)
	if again.at("id") != id || len(again.at("entitlements").([]any)) != 0 {
		t.Errorf("again = %v", again.body)
	}
	if n := s.count("SELECT count(*) FROM audit_entries WHERE object_type = 'entitlements'"); n != 4 {
		t.Errorf("%d entries about rights in the history, want 4", n)
	}
}

func escape(text string) string {
	return strings.NewReplacer(" ", "%20", `"`, "%22", "'", "%27", "=", "%3D").Replace(text)
}

func TestTurningAnAccountOffEndsItsTokens(t *testing.T) {
	t.Parallel()
	s, ada, mei, _, _ := newPeopleSite(t)
	token := s.bearer(mei.want(200, "POST", "/api/2.0/token/create", `{"comment":"laptop"}`).at("token_value"))
	token.want(200, "GET", scimPath+"Me", "")
	ada.want(200, "PATCH", scimPath+"Users/"+s.mei, `{"Operations":[{"op":"replace","path":"active","value":"False"}]}`)
	token.want(401, "GET", scimPath+"Me", "")
	mei.want(401, "GET", scimPath+"Me", "")
	// The last administrator stays.
	ada.want(400, "PATCH", scimPath+"Users/"+s.ada, `{"Operations":[{"op":"replace","path":"active","value":false}]}`)
	ada.want(400, "DELETE", scimPath+"Users/"+s.ada, "")
	ada.want(200, "GET", scimPath+"Me", "")
}

func TestGroupsOverTheCompatibleAPI(t *testing.T) {
	t.Parallel()
	s, ada, mei, _, noamID := newPeopleSite(t)
	_, robotID, _ := s.robot(ada)
	made := ada.want(201, "POST", scimPath+"Groups", fmt.Sprintf(`{"displayName":"Analysts","members":[{"value":%q},{"value":%q}],"entitlements":[{"value":"allow-cluster-create"}]}`, s.mei, robotID))
	strict[compatible.IamGroup](made)
	path := scimPath + "Groups/" + made.at("id").(string)
	members := func() string {
		got := ada.want(200, "GET", path, "")
		return got.texts(got.at("members"), "display")
	}
	if got := members(); got != "Mei Tanaka, Night load" {
		t.Errorf("members = %s", got)
	}
	for _, name := range []string{"analysts", "admins", "Users", "Everyone"} {
		ada.want(409, "POST", scimPath+"Groups", fmt.Sprintf(`{"displayName":%q}`, name))
	}
	ada.want(400, "POST", "/datawell/1/group", `{"name":"admins"}`)
	ada.want(200, "PATCH", path, fmt.Sprintf(`{"Operations":[{"op":"add","path":"members","value":[{"value":%q},{"value":%q}]},{"op":"remove","path":"members[value eq \"%s\"]"}]}`, noamID, s.mei, robotID))
	if got := members(); got != "Mei Tanaka, Noam Levy" {
		t.Errorf("members = %s", got)
	}
	ada.want(400, "PATCH", path, `{"Operations":[{"op":"add","path":"members","value":[{"value":"999"}]}]}`)
	ada.want(200, "PUT", path, fmt.Sprintf(`{"displayName":"Analysis","members":[{"value":%q}]}`, noamID))
	if got := members(); got != "Noam Levy" {
		t.Errorf("members = %s", got)
	}

	// The built-in groups have the names that programs expect.
	list := ada.want(200, "GET", scimPath+"Groups", "")
	strict[compatible.IamListGroupsResponse](list)
	if got := list.texts(list.at("Resources"), "displayName"); got != "admins, Analysis, users" {
		t.Errorf("groups = %s", got)
	}
	admins := scimPath + "Groups/" + s.one("SELECT group_id::text FROM groups WHERE built_in = 'administrators'")
	everyone := scimPath + "Groups/" + s.one("SELECT group_id::text FROM groups WHERE built_in = 'everyone'")
	mei.want(403, "GET", scimPath+"Users", "")
	ada.want(200, "PATCH", admins, fmt.Sprintf(`{"Operations":[{"op":"add","path":"members","value":[{"value":%q}]}]}`, s.mei))
	mei.want(200, "GET", scimPath+"Users", "")
	ada.want(200, "PATCH", admins, fmt.Sprintf(`{"Operations":[{"op":"remove","path":"members[value eq \"%s\"]"}]}`, s.mei))
	mei.want(403, "GET", scimPath+"Users", "")
	// A program can't be the only administrator.
	ada.want(400, "PUT", admins, fmt.Sprintf(`{"displayName":"admins","members":[{"value":%q}]}`, robotID))
	ada.want(400, "PATCH", everyone, fmt.Sprintf(`{"Operations":[{"op":"remove","path":"members[value eq \"%s\"]"}]}`, s.mei))
	ada.want(400, "PATCH", admins, `{"Operations":[{"op":"replace","path":"displayName","value":"Bosses"}]}`)
	ada.want(400, "DELETE", admins, "")
	ada.want(204, "DELETE", path, "")
	ada.want(404, "GET", path, "")
}

func TestServiceAccounts(t *testing.T) {
	t.Parallel()
	s, ada, _, _, _ := newPeopleSite(t)
	robot, id, application := s.robot(ada)
	path := scimPath + "ServicePrincipals/" + id
	got := ada.want(200, "GET", path, "")
	strict[compatible.IamServicePrincipal](got)
	list := ada.want(200, "GET", scimPath+"ServicePrincipals?filter="+escape(`applicationId eq "`+application+`"`), "")
	strict[compatible.IamListServicePrincipalResponse](list)
	if number(list.at("totalResults")) != "1" {
		t.Errorf("found %v", list.body)
	}
	// It isn't a person: not in lists of people, and without a way to sign in.
	ada.want(404, "GET", scimPath+"Users/"+id, "")
	if people := ada.want(200, "GET", "/datawell/1/people", ""); number(people.at("total")) != "3" {
		t.Errorf("people = %v", people.body)
	}
	ada.want(404, "POST", "/datawell/1/people/"+id+"/link", "")
	ada.want(400, "POST", scimPath+"ServicePrincipals", `{"displayName":"x","applicationId":"7"}`)
	ada.want(409, "POST", scimPath+"ServicePrincipals", fmt.Sprintf(`{"displayName":"x","applicationId":%q}`, application))
	ada.want(404, "POST", "/api/2.0/token-management/on-behalf-of/tokens", `{"application_id":"nobody"}`)
	ada.want(204, "DELETE", path, "")
	robot.want(401, "GET", scimPath+"Me", "")
}

func TestTokens(t *testing.T) {
	t.Parallel()
	s, ada, mei, _, _ := newPeopleSite(t)
	first := mei.want(200, "POST", "/api/2.0/token/create", `{"comment":"laptop","lifetime_seconds":3600}`)
	strict[compatible.SettingsCreateTokenResponse](first)
	laptop := s.bearer(first.at("token_value"))
	id := first.at("token_info", "token_id")

	// A token that this one makes ends no later, and goes with it.
	second := laptop.want(200, "POST", "/api/2.0/token/create", `{"comment":"copy"}`)
	if a, b := first.at("token_info", "expiry_time"), second.at("token_info", "expiry_time"); a != b {
		t.Errorf("the second token ends at %v, the first at %v", b, a)
	}
	copied := s.bearer(second.at("token_value"))
	list := copied.want(200, "GET", "/api/2.0/token/list", "")
	strict[compatible.SettingsListPublicTokensResponse](list)
	if got := list.texts(list.at("token_infos"), "comment"); got != "copy, laptop" {
		t.Errorf("tokens = %s", got)
	}
	// Someone else's token looks like one that doesn't exist.
	ada.want(404, "POST", "/api/2.0/token/delete", fmt.Sprintf(`{"token_id":%q}`, id))
	mei.want(200, "POST", "/api/2.0/token/delete", fmt.Sprintf(`{"token_id":%q}`, id))
	laptop.want(401, "GET", "/api/2.0/token/list", "")
	copied.want(401, "GET", "/api/2.0/token/list", "")

	old := s.bearer(mei.want(200, "POST", "/api/2.0/token/create", `{"comment":"old","lifetime_seconds":3600}`).at("token_value"))
	s.exec("UPDATE api_tokens SET expires_at = now() - interval '1 second' WHERE name = 'old'")
	old.want(401, "GET", "/api/2.0/token/list", "")
	mei.want(400, "POST", "/api/2.0/token/create", `{"lifetime_seconds":-1}`)
	mei.want(400, "POST", "/api/2.0/token/create", `{"scopes":["sql"]}`)

	mei.want(200, "POST", "/api/2.0/token/create", `{"comment":"tablet"}`)
	all := ada.want(200, "GET", "/api/2.0/token-management/tokens?created_by_username=mei@example.com", "")
	strict[compatible.SettingsListTokensResponse](all)
	if got := all.texts(all.at("token_infos"), "comment"); got != "tablet" {
		t.Errorf("Mei's tokens = %s", got)
	}
	path := "/api/2.0/token-management/tokens/" + all.at("token_infos", 0, "token_id").(string)
	strict[compatible.SettingsGetTokenResponse](ada.want(200, "GET", path, ""))
	ada.want(200, "DELETE", path, "")
	ada.want(404, "GET", path, "")
}

func TestWhoMayUseTokens(t *testing.T) {
	t.Parallel()
	s, ada, mei, noam, _ := newPeopleSite(t)
	token := s.bearer(mei.want(200, "POST", "/api/2.0/token/create", `{}`).at("token_value"))
	const path = "/api/2.0/permissions/authorization/tokens"
	got := ada.want(200, "GET", path, "")
	strict[compatible.IamObjectPermissions](got)
	if got.at("object_id") != "/authorization/tokens" || got.at("object_type") != "tokens" || got.texts(got.at("access_control_list"), "group_name") != "users, admins" {
		t.Errorf("permissions = %v", got.body)
	}
	ada.want(200, "PUT", path, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_USE"}]}`)
	token.want(401, "GET", scimPath+"Me", "") // existing ones stop too
	mei.want(403, "POST", "/api/2.0/token/create", `{}`)
	mei.want(403, "POST", "/datawell/1/tokens", `{"name":"x"}`)
	noam.want(200, "POST", "/api/2.0/token/create", `{}`)
	ada.want(200, "POST", "/api/2.0/token/create", `{}`)
	ada.want(200, "PATCH", path, `{"access_control_list":[{"group_name":"users","permission_level":"CAN_USE"}]}`)
	token.want(200, "GET", scimPath+"Me", "")
}

// Folders and reports exist only here. They stand for what later items bring.
func newObjects(t *testing.T) (s *site, ada, mei, noam *client) {
	s, ada, mei, noam, _ = newPeopleSite(t)
	s.exec(`INSERT INTO object_kinds VALUES ('folders', 'folder'), ('reports', 'report')`)
	s.exec(`INSERT INTO object_levels SELECT kind, level, rank FROM (VALUES ('CAN_READ', 1), ('CAN_EDIT', 2), ('CAN_MANAGE', 3), ('IS_OWNER', 4)) l (level, rank), unnest(ARRAY['folders', 'reports']) kind`)
	s.exec(`INSERT INTO objects (kind, id) VALUES ('folders', '1'), ('reports', '8')`)
	s.exec(`INSERT INTO objects VALUES ('folders', '2', 'folders', '1'), ('reports', '7', 'folders', '2')`)
	s.exec(`INSERT INTO object_grants (kind, id, level, user_id) VALUES ('reports', '7', 'IS_OWNER', $1), ('folders', '1', 'CAN_READ', $2)`, s.mei, s.one("SELECT user_id::text FROM users WHERE email = 'noam@example.com'"))
	return s, ada, mei, noam
}

func TestAccessToObjects(t *testing.T) {
	t.Parallel()
	s, _, _, _ := newObjects(t)
	noam := s.one("SELECT user_id::text FROM users WHERE email = 'noam@example.com'")
	rank := func(person, kind, id string) string {
		return s.one("SELECT access_rank($1, $2, $3)::text", person, kind, id)
	}
	for _, c := range []struct{ name, person, kind, id, want string }{
		{"administrators can do everything", s.ada, "reports", "8", "4"},
		{"but not with what doesn't exist", s.ada, "reports", "9", "0"},
		{"the owner", s.mei, "reports", "7", "4"},
		{"nothing given", s.mei, "reports", "8", "0"},
		{"access to a report isn't access to its folder", s.mei, "folders", "2", "0"},
		{"from two folders up", noam, "reports", "7", "1"},
		{"nobody", "0", "reports", "7", "0"},
	} {
		if got := rank(c.person, c.kind, c.id); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	s.exec("INSERT INTO groups (name) VALUES ('Editors')")
	s.exec("INSERT INTO group_members SELECT group_id, $1 FROM groups WHERE name = 'Editors'", noam)
	s.exec("INSERT INTO object_grants (kind, id, level, group_id) SELECT 'reports', '7', 'CAN_EDIT', group_id FROM groups WHERE name = 'Editors'")
	if got := rank(noam, "reports", "7"); got != "2" {
		t.Errorf("the best of several levels: %s", got)
	}
	s.deactivate(noam)
	if got := rank(noam, "reports", "7"); got != "0" {
		t.Errorf("an account that is turned off: %s", got)
	}
	if err := access.Check(t.Context(), s.db, 1, "reports", "7", "CAN_FLY"); err == nil {
		t.Error("an unknown level was allowed")
	}
}

func TestPermissionsOfObjects(t *testing.T) {
	t.Parallel()
	s, ada, mei, noam := newObjects(t)
	const path = "/api/2.0/permissions/reports/7"
	got := mei.want(200, "GET", path, "")
	strict[compatible.IamObjectPermissions](got)
	inheritedPerm := got.at("access_control_list", 1, "all_permissions", 0).(map[string]any)
	if got.at("object_type") != "report" || got.texts(got.at("access_control_list"), "display_name") != "Mei Tanaka, Noam Levy, <nil>" ||
		inheritedPerm["inherited"] != true || inheritedPerm["inherited_from_object"] != nil {
		t.Errorf("permissions = %v", got.body)
	}
	// Someone who can see the ancestor folder also sees which one the grant came from.
	adaGot := ada.want(200, "GET", path, "")
	strict[compatible.IamObjectPermissions](adaGot)
	if adaGot.at("access_control_list", 1, "all_permissions", 0, "inherited_from_object", 0) != "/folders/1" {
		t.Errorf("admin permissions = %v", adaGot.body)
	}
	strict[compatible.IamGetPermissionLevelsResponse](mei.want(200, "GET", path+"/permissionLevels", ""))

	// Reading isn't enough to see or change who else may do what, and an object that
	// someone may not see looks like one that doesn't exist.
	noam.want(403, "GET", path, "")
	noam.want(403, "PATCH", path, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_MANAGE"}]}`)
	hidden := noam.want(404, "GET", "/api/2.0/permissions/reports/8", "").at("message")
	if gone := noam.want(404, "GET", "/api/2.0/permissions/reports/9", "").at("message"); gone != hidden {
		t.Errorf("a hidden object says %q, a missing one %q", hidden, gone)
	}
	noam.want(404, "PUT", "/api/2.0/permissions/reports/8", `{"access_control_list":[]}`)

	mei.want(200, "PATCH", path, `{"access_control_list":[{"user_name":"NOAM@example.com","permission_level":"CAN_MANAGE"}]}`)
	noam.want(200, "GET", path, "")
	mei.want(200, "PATCH", path, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_EDIT"}]}`)
	noam.want(403, "GET", path, "")
	for _, entry := range []string{
		`{"permission_level":"CAN_READ"}`, `{"user_name":"noam@example.com","group_name":"users","permission_level":"CAN_READ"}`,
		`{"user_name":"noam@example.com"}`, `{"user_name":"noam@example.com","permission_level":"CAN_RUN"}`, `{"user_name":"nobody@example.com","permission_level":"CAN_READ"}`,
		`{"group_name":"users","permission_level":"IS_OWNER"}`, `{"group_name":"admins","permission_level":"CAN_READ"}`, `{"user_name":"mei@example.com","permission_level":"CAN_READ"}`,
	} {
		mei.want(400, "PATCH", path, `{"access_control_list":[`+entry+`]}`)
	}
	// PUT replaces the others and keeps the owner. A failure changes nothing.
	mei.want(400, "PUT", path, `{"access_control_list":[{"user_name":"nobody@example.com","permission_level":"CAN_READ"}]}`)
	if n := s.count("SELECT count(*) FROM object_grants WHERE kind = 'reports'"); n != 2 {
		t.Errorf("%d grants after a failure, want 2", n)
	}
	mei.want(200, "PUT", path, `{"access_control_list":[]}`)
	// Handing it over leaves one owner.
	mei.want(200, "PATCH", path, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"IS_OWNER"}]}`)
	mei.want(404, "GET", path, "")
	noam.want(200, "GET", path, "")
	ada.want(200, "GET", path, "")
	if got := s.one("SELECT string_agg(DISTINCT actor_name, ', ' ORDER BY actor_name) FROM audit_entries WHERE object_type = 'object_grants'"); got != "Mei Tanaka" {
		t.Errorf("the history names %s", got)
	}
}

func TestRightsThroughGroups(t *testing.T) {
	t.Parallel()
	s, _, _, _, noamID := newPeopleSite(t)
	may := func(person, right string) string { return s.one("SELECT entitled($1, $2)::text", person, right) }
	if may(s.ada, "allow-cluster-create") != "true" || may(s.mei, "allow-cluster-create") != "false" || may(s.mei, "workspace-access") != "true" {
		t.Error("the rights at the start are wrong")
	}
	s.exec("INSERT INTO groups (name) VALUES ('Engineers')")
	s.exec("INSERT INTO group_members SELECT group_id, $1 FROM groups WHERE name = 'Engineers'", s.mei)
	s.exec("INSERT INTO entitlements (name, group_id) SELECT 'allow-cluster-create', group_id FROM groups WHERE name = 'Engineers'")
	if may(s.mei, "allow-cluster-create") != "true" || may(noamID, "allow-cluster-create") != "false" {
		t.Error("a right of a group reaches the wrong people")
	}
	s.deactivate(s.mei)
	if may(s.mei, "allow-cluster-create") != "false" {
		t.Error("an account that is turned off still has rights")
	}
}
