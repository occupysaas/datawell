package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/sql"
)

const (
	queryPath    = "/api/2.0/sql/queries"
	ownQueryPath = "/datawell/1/query"
)

// saved makes a query and returns its ID.
func (c *client) saved(name, text string) string {
	c.site.t.Helper()
	body, _ := json.Marshal(map[string]any{"query": map[string]any{"display_name": name, "query_text": text}})
	made := c.want(200, "POST", queryPath, string(body))
	strict[compatible.SqlQuery](made)
	return made.at("id").(string)
}

// grants lets someone else use a query.
func (c *client) grants(id, field, who, level string) {
	c.site.t.Helper()
	c.want(200, "PATCH", "/api/2.0/permissions/queries/"+id, fmt.Sprintf(`{"access_control_list":[{%q:%q,"permission_level":%q}]}`, field, who, level))
}

func change(version any, text string) string {
	return fmt.Sprintf(`{"name":"Sales","description":"","text":%q,"warehouseId":"","version":%v}`, text, version)
}

func TestSavedQueries(t *testing.T) {
	t.Parallel()
	s, _, _, mei, noam, warehouse := newSQLSite(t)
	made := mei.want(200, "POST", queryPath, `{"auto_resolve_display_name":true,"query":{"display_name":" Sales ","query_text":"SELECT :day","description":"Per day","warehouse_id":"`+warehouse+`",
		"catalog":"main","schema":"shop","apply_auto_limit":true,"tags":["money"],"run_as_mode":"VIEWER","parent_path":"/Workspace/Users/mei@example.com/",
		"parameters":[{"name":"day","title":"Day","text_value":{"value":"Monday"}}]}}`)
	strict[compatible.SqlQuery](made)
	for field, want := range map[string]any{
		"display_name": "Sales", "query_text": "SELECT :day", "description": "Per day", "warehouse_id": warehouse, "catalog": "main", "schema": "shop",
		"apply_auto_limit": true, "run_as_mode": "VIEWER", "parent_path": "/Users/mei@example.com", "owner_user_name": "mei@example.com",
		"last_modifier_user_name": "mei@example.com", "lifecycle_state": "ACTIVE",
	} {
		if made.at(field) != want {
			t.Errorf("%s is %v, want %v", field, made.at(field), want)
		}
	}
	if made.at("parameters", 0, "text_value", "value") != "Monday" || made.at("tags", 0) != "money" {
		t.Errorf("gives %v", made.body)
	}
	id := made.at("id").(string)
	path := queryPath + "/" + id
	if own := mei.want(200, "GET", ownQueryPath+"/"+id, ""); own.at("hasParameters") != true || own.at("level") != "CAN_MANAGE" {
		t.Errorf("the page gets %v", own.body)
	}

	// Only what the mask names changes, and what it names without a value becomes empty.
	got := mei.want(200, "PATCH", path, `{"update_mask":"query_text, description","query":{"query_text":"SELECT 2","display_name":"ignored"}}`)
	strict[compatible.SqlQuery](got)
	if got.at("query_text") != "SELECT 2" || got.at("description") != "" || got.at("display_name") != "Sales" {
		t.Errorf("after a change: %v", got.body)
	}
	if got = mei.want(200, "PATCH", path, `{"update_mask":"*","query":{"display_name":"Sold"}}`); got.at("display_name") != "Sold" || got.at("query_text") != "SELECT 2" {
		t.Errorf("after a change of all: %v", got.body)
	}
	for _, body := range []string{
		`{"query":{"display_name":"a"}}`,
		`{"update_mask":"","query":{"display_name":"a"}}`,
		`{"update_mask":"display_name","query":{}}`,
		`{"update_mask":"display_name","query":{"display_name":7}}`,
		`{"update_mask":"parent_path","query":{"parent_path":"/Shared"}}`,
		`{"update_mask":"color","query":{"color":"red"}}`,
		`{"update_mask":"run_as_mode","query":{"run_as_mode":"OWNER"}}`,
		`{"update_mask":"warehouse_id","query":{"warehouse_id":"nowhere"}}`,
		`{"update_mask":"owner_user_name","query":{"owner_user_name":"nobody@example.com"}}`,
	} {
		mei.want(400, "PATCH", path, body)
	}
	for _, query := range []string{
		`{}`, `{"display_name":" "}`, `{"display_name":"` + strings.Repeat("a", 256) + `"}`, `{"display_name":"a\nb"}`,
		`{"display_name":"a","run_as_mode":"OWNER"}`, `{"display_name":"a","parent_path":"/Shared"}`, `{"display_name":"a","parent_path":"/Users/noam@example.com"}`,
		`{"display_name":"a","warehouse_id":"nowhere"}`, `{"display_name":"a","query_text":"\u0000"}`, `{"display_name":"a","parameters":[{"name":"\u0000"}]}`,
		`{"display_name":"a","owner_user_name":"noam@example.com"}`,
	} {
		mei.want(400, "POST", queryPath, `{"query":`+query+`}`)
	}

	// Another owner can manage it.
	got = mei.want(200, "PATCH", path, `{"update_mask":"owner_user_name","query":{"owner_user_name":"noam@example.com"}}`)
	if got.at("owner_user_name") != "noam@example.com" || got.at("parent_path") != "/Users/noam@example.com" {
		t.Errorf("after giving it away: %v", got.body)
	}
	noam.want(200, "DELETE", path, "")
	if s.count("SELECT count(*) FROM audit_entries WHERE object_type = 'queries' AND changes::text LIKE '%SELECT 2%'") != 0 {
		t.Error("the history has the text of a query")
	}
	if n := s.count("SELECT count(*) FROM audit_entries WHERE object_type = 'queries'"); n < 4 {
		t.Errorf("the history has %d entries", n)
	}
}

func TestWhoMayUseASavedQuery(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, noam, _ := newSQLSite(t)
	id := mei.saved("Sales", "SELECT 1")
	path, own := queryPath+"/"+id, ownQueryPath+"/"+id
	const patch = `{"update_mask":"description","query":{"description":"x"}}`
	version := func() any { return ada.want(200, "GET", own, "").at("version") }
	count := func(c *client) int { return len(c.want(200, "GET", queryPath, "").at("results").([]any)) }
	total := func(c *client, scope string) any {
		return c.want(200, "GET", ownQueryPath+"?scope="+scope, "").at("total")
	}

	// For a stranger it's as if it doesn't exist, whatever they try.
	try := func(c *client, read, edit, manage int) {
		t.Helper()
		c.want(read, "GET", path, "")
		c.want(read, "GET", own, "")
		c.want(edit, "PATCH", path, patch)
		c.want(edit, "PUT", own, change(version(), "SELECT 1"))
		c.want(manage, "GET", "/api/2.0/permissions/queries/"+id, "")
		c.want(manage, "PATCH", path, `{"update_mask":"owner_user_name","query":{"owner_user_name":"ada@example.com"}}`)
		c.want(manage, "DELETE", path, "")
		restored := manage
		if manage == 200 {
			restored = 204
		}
		c.want(restored, "POST", own+"/restore", "")
	}
	private, nothing := noam.want(404, "GET", path, ""), noam.want(404, "GET", queryPath+"/nothing", "")
	if fmt.Sprint(private.body) != fmt.Sprint(nothing.body) {
		t.Errorf("a stranger can tell them apart: %v and %v", private.body, nothing.body)
	}
	robot, _, application := s.robot(ada)
	for _, one := range []struct {
		c          *client
		field, who string
	}{{noam, "user_name", "noam@example.com"}, {robot, "service_principal_name", application}} {
		try(one.c, 404, 404, 404)
		if count(one.c) != 0 || total(one.c, "shared") != 0.0 {
			t.Error("a stranger finds it in a list")
		}
		mei.grants(id, one.field, one.who, "CAN_READ")
		try(one.c, 200, 403, 403)
		if count(one.c) != 1 || total(one.c, "shared") != 1.0 || total(one.c, "mine") != 0.0 {
			t.Error("whom it's shared with doesn't find it")
		}
		mei.grants(id, one.field, one.who, "CAN_RUN")
		try(one.c, 200, 403, 403)
		mei.grants(id, one.field, one.who, "CAN_EDIT")
		try(one.c, 200, 200, 403)
	}
	// In the trash, only those who manage it see it.
	mei.want(200, "DELETE", path, "")
	noam.want(404, "GET", path, "")
	noam.want(404, "PATCH", path, patch)
	if count(noam)+count(mei) != 0 || total(noam, "shared") != 0.0 || total(noam, "trash") != 0.0 || total(mei, "trash") != 1.0 || total(ada, "trash") != 1.0 {
		t.Error("a list shows the trash to the wrong people")
	}
	mei.want(204, "POST", own+"/restore", "")
	try(ada, 200, 200, 200) // which gives it to Ada
	mei.grants(id, "user_name", "noam@example.com", "CAN_MANAGE")
	try(noam, 200, 200, 200)

	s.deactivate(s.one("SELECT user_id::text FROM users WHERE email = 'noam@example.com'"))
	noam.want(401, "GET", path, "")
	noam.want(401, "GET", queryPath, "")
	s.exec("DELETE FROM entitlements WHERE name = 'databricks-sql-access'")
	mei.want(403, "GET", queryPath, "")
	mei.want(403, "GET", path, "")
}

func TestTheTrashForQueries(t *testing.T) {
	t.Parallel()
	s, _, _, mei, _, _ := newSQLSite(t)
	service := &sql.Service{DB: s.db}
	id, stays := mei.saved("Old", "SELECT 1"), mei.saved("New", "SELECT 2")
	path := queryPath + "/" + id
	for _, one := range []string{id, stays} {
		mei.want(200, "DELETE", queryPath+"/"+one, "")
	}
	got := mei.want(200, "GET", path, "")
	strict[compatible.SqlQuery](got)
	if got.at("lifecycle_state") != "TRASHED" {
		t.Errorf("deleted: %v", got.body)
	}
	mei.want(400, "PATCH", path, `{"update_mask":"description","query":{"description":"x"}}`)
	mei.want(400, "PUT", ownQueryPath+"/"+id, change(1, "SELECT 1"))
	// Deleting again doesn't make it stay longer.
	s.exec("UPDATE queries SET trashed_at = now() - interval '29 days' WHERE query_id = $1", id)
	mei.want(200, "DELETE", path, "")
	if err := service.Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	mei.want(200, "GET", path, "")
	s.exec("UPDATE queries SET trashed_at = trashed_at - interval '2 days' WHERE query_id = $1", id)
	if err := service.Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	mei.want(404, "GET", path, "")
	mei.want(404, "POST", ownQueryPath+"/"+id+"/restore", "")
	if s.count("SELECT count(*) FROM objects WHERE kind = 'queries'") != 1 || s.count("SELECT count(*) FROM object_grants WHERE kind = 'queries'") != 1 {
		t.Error("something of it is left")
	}
	mei.want(204, "POST", ownQueryPath+"/"+stays+"/restore", "")
	if got := mei.want(200, "GET", queryPath+"/"+stays, ""); got.at("lifecycle_state") != "ACTIVE" {
		t.Errorf("taken back: %v", got.body)
	}
}

func TestTwoPeopleSaveAQuery(t *testing.T) {
	t.Parallel()
	_, _, _, mei, noam, _ := newSQLSite(t)
	id := mei.saved("Sales", "SELECT 1")
	mei.grants(id, "user_name", "noam@example.com", "CAN_EDIT")
	own := ownQueryPath + "/" + id
	version := mei.want(200, "GET", own, "").at("version")
	var wait sync.WaitGroup
	codes := make([]int, 2)
	for i, c := range []*client{mei, noam} {
		wait.Go(func() {
			var err error
			if codes[i], err = c.send("PUT", own, change(version, fmt.Sprint("SELECT ", i+10))); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	first := 0
	if codes[1] == 200 {
		first = 1
	}
	if codes[first] != 200 || codes[1-first] != 409 {
		t.Fatalf("they got %v", codes)
	}
	now := mei.want(200, "GET", own, "")
	if now.at("text") != fmt.Sprint("SELECT ", first+10) {
		t.Errorf("it is now %v", now.body)
	}
	// A change over the compatible API counts too.
	mei.want(200, "PATCH", queryPath+"/"+id, `{"update_mask":"description","query":{"description":"x"}}`)
	noam.want(409, "PUT", own, change(now.at("version"), "SELECT 3"))
}

func TestListsOfQueries(t *testing.T) {
	t.Parallel()
	s, _, _, mei, _, _ := newSQLSite(t)
	for i := range 5 {
		mei.saved(fmt.Sprintf("Query %d", i), "SELECT 1")
	}
	s.exec("UPDATE queries SET created_at = now() - interval '1 day'") // so that only the ID tells them apart
	seen, token := map[any]bool{}, ""
	for range 10 {
		page := mei.want(200, "GET", queryPath+"?page_size=2&page_token="+token, "")
		for _, one := range page.at("results").([]any) {
			seen[one.(map[string]any)["id"]] = true
			if _, has := one.(map[string]any)["parent_path"]; has {
				t.Error("a list has parent_path")
			}
		}
		next, more := page.at("next_page_token").(string)
		if !more {
			break
		}
		// The query where the page ended can be gone by then.
		if token == "" {
			mei.want(200, "DELETE", queryPath+"/"+next[strings.Index(next, "_")+1:], "")
		}
		token = next
	}
	if len(seen) != 5 {
		t.Errorf("the pages have %d", len(seen))
	}
	for _, wrong := range []string{"page_size=a", "page_size=-1", "page_token=a", "page_token=1_%00", "page_token=-1000000000000000000_x", "page_token=9000000000000000000_x"} {
		mei.want(400, "GET", queryPath+"?"+wrong, "")
	}
	mei.saved("Stock left", "SELECT 1")
	found := mei.want(200, "GET", ownQueryPath+"?scope=mine&query=STOCK+l&maxResults=1", "")
	if found.at("total") != 1.0 || found.at("values", 0, "name") != "Stock left" || found.at("values", 0, "text") != "" {
		t.Errorf("a search gives %v", found.body)
	}
	mei.want(400, "GET", ownQueryPath, "")
	mei.want(400, "GET", ownQueryPath+"?scope=all", "")
}

func TestGroupsToShareWith(t *testing.T) {
	t.Parallel()
	s, ada, mei, noam, _ := newPeopleSite(t)
	ada.want(201, "POST", scimPath+"Groups", `{"displayName":"Night","members":[{"value":"`+s.mei+`"}]}`)
	names := func(c *client) string {
		got := c.want(200, "GET", "/datawell/1/sharing/group", "")
		return got.texts(got.at("values"), "name")
	}
	for who, want := range map[*client]string{ada: "users, Night", mei: "users, Night", noam: "users"} {
		if got := names(who); got != want {
			t.Errorf("gives %q, want %q", got, want)
		}
	}
}

func TestStopSharingAQuery(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, noam, _ := newSQLSite(t)
	robot, _, application := s.robot(ada)
	id := mei.saved("Sales", "SELECT 1")
	mei.grants(id, "user_name", "noam@example.com", "CAN_EDIT")
	mei.grants(id, "service_principal_name", application, "CAN_RUN")
	mei.grants(id, "group_name", "users", "CAN_READ")
	path := "/datawell/1/sharing/queries/" + id
	noam.want(403, "DELETE", path+"?groupName=users", "")
	mei.want(400, "DELETE", path, "")
	mei.want(400, "DELETE", path+"?groupName=users&userName=noam@example.com", "")
	mei.want(400, "DELETE", path+"?userName=nobody@example.com", "")
	mei.want(400, "PATCH", "/api/2.0/permissions/queries/"+id, `{"access_control_list":[{"group_name":"admins","user_name":"noam@example.com","permission_level":"CAN_MANAGE"}]}`)
	// Only the one that is named loses it.
	mei.want(204, "DELETE", path+"?groupName=users", "")
	noam.want(200, "PATCH", queryPath+"/"+id, `{"update_mask":"description,description","query":{"description":"x"}}`)
	robot.want(200, "GET", queryPath+"/"+id, "")
	mei.want(204, "DELETE", path+"?userName=noam@example.com", "")
	noam.want(404, "GET", queryPath+"/"+id, "")
	noam.want(404, "DELETE", path+"?userName=mei@example.com", "")
	mei.want(204, "DELETE", path+"?servicePrincipalName="+application, "")
	robot.want(404, "GET", queryPath+"/"+id, "")
	mei.want(200, "GET", queryPath+"/"+id, "")
}

// The cleanup leaves a query alone that someone is just taking back.
func TestTakingAQueryBackDuringTheCleanup(t *testing.T) {
	t.Parallel()
	s, _, _, mei, _, _ := newSQLSite(t)
	id := mei.saved("Old", "SELECT 1")
	mei.want(200, "DELETE", queryPath+"/"+id, "")
	s.exec("UPDATE queries SET trashed_at = now() - interval '31 days'")
	tx, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), "SELECT FROM objects WHERE kind = 'queries' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	if err := (&sql.Service{DB: s.db}).Tidy(t.Context()); err != nil { // which doesn't wait
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "UPDATE queries SET trashed_at = NULL"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	mei.want(200, "GET", queryPath+"/"+id, "")
}

func TestTheChartOfAQuery(t *testing.T) {
	t.Parallel()
	_, _, _, mei, _, _ := newSQLSite(t)
	id := mei.saved("Sales", "SELECT 1")
	own := ownQueryPath + "/" + id
	save := func(status int, version any, chart string) reply {
		t.Helper()
		return mei.want(status, "PUT", own, fmt.Sprintf(`{"name":"Sales","description":"","text":"","warehouseId":"","version":%v%s}`, version, chart))
	}
	if got := mei.want(200, "GET", own, ""); got.at("chart") != nil {
		t.Errorf("a new query has the chart %v", got.at("chart"))
	}
	const line = `,"chart":{"kind":"line","x":"day","y":["bikes","שלום \"x\""]}`
	save(200, 1, line)
	// Changes over the compatible API keep it, and don't show it.
	if got := mei.want(200, "PATCH", queryPath+"/"+id, `{"update_mask":"description","query":{"description":"x"}}`); got.at("chart") != nil {
		t.Error("the compatible API shows a field that it doesn't have")
	}
	got := mei.want(200, "GET", own, "")
	if got.at("chart", "kind") != "line" || got.at("chart", "x") != "day" || got.at("chart", "y", 1) != `שלום "x"` {
		t.Errorf("the chart is %v", got.at("chart"))
	}
	for _, wrong := range []string{
		`{"kind":"pie","x":"a","y":["b"]}`, `{"kind":"bar","x":"a","y":[]}`, `{"kind":"bar","x":"a"}`, `{"kind":"bar","x":"a","y":["1","2","3","4","5","6"]}`,
		`{"kind":"bar","x":"\u0000","y":["b"]}`, `{"kind":"bar","x":"a","y":["` + strings.Repeat("a", 1001) + `"]}`, `{"kind":7}`, `{"kind":"bar","y":[null]}`, `{"kind":"bar","x":"a","y":["b","b"]}`,
	} {
		save(400, got.at("version"), `,"chart":`+wrong)
	}
	if got = save(200, got.at("version"), ""); got.at("chart") != nil {
		t.Errorf("taken away, but there is %v", got.at("chart"))
	}
}

func TestACopyOfAQuery(t *testing.T) {
	t.Parallel()
	_, _, _, mei, noam, _ := newSQLSite(t)
	id := mei.want(200, "POST", queryPath, `{"query":{"display_name":"Sales","query_text":"SELECT :day","catalog":"main","parameters":[{"name":"day","text_value":{"value":"Monday"}}]}}`).at("id").(string)
	copied := func(c *client, status int, version any) reply {
		t.Helper()
		return c.want(status, "POST", ownQueryPath, fmt.Sprintf(`{"name":"Mine","description":"d","text":"SELECT :day + 1","warehouseId":"","chart":{"kind":"bar","x":"a","y":["b"]},"copyOf":{"id":%q,"version":%v}}`, id, version))
	}
	copied(noam, 404, 1)
	mei.grants(id, "user_name", "noam@example.com", "CAN_READ")
	made := copied(noam, 200, 1)
	if made.at("hasParameters") != true || made.at("chart", "x") != "a" || made.at("text") != "SELECT :day + 1" || made.at("level") != "CAN_MANAGE" || made.at("owner") != "noam@example.com" {
		t.Errorf("the copy is %v", made.body)
	}
	if full := noam.want(200, "GET", queryPath+"/"+made.at("id").(string), ""); full.at("catalog") != "main" || full.at("parameters", 0, "name") != "day" {
		t.Errorf("the copy is %v", full.body)
	}
	mei.want(404, "GET", queryPath+"/"+made.at("id").(string), "") // which is private again
	mei.want(200, "PATCH", queryPath+"/"+id, `{"update_mask":"parameters","query":{}}`)
	copied(noam, 409, 1)
	noam.want(400, "POST", ownQueryPath, `{"name":"","description":"","text":"","warehouseId":""}`)
}
