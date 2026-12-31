package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/occupysaas/datawell/internal/api/compatible"
)

const grantsAPI = ucAPI + "/permissions/"

// share changes who may do what, and wants a status.
func (c *client) share(status int, on, who, add, remove string) reply {
	c.site.t.Helper()
	list := func(names string) string {
		if names == "" {
			return "[]"
		}
		return `["` + strings.ReplaceAll(names, " ", `","`) + `"]`
	}
	return c.want(status, "PATCH", grantsAPI+on, fmt.Sprintf(`{"changes":[{"principal":%q,"add":%s,"remove":%s}]}`, who, list(add), list(remove)))
}

// has lists rights, such as "mei@example.com: SELECT; users: MODIFY SELECT".
func (r reply) has() string {
	var all []string
	parts, _ := r.at("privilege_assignments").([]any)
	for _, p := range parts {
		var names []string
		for _, one := range p.(map[string]any)["privileges"].([]any) {
			if e, ok := one.(map[string]any); ok {
				name := e["privilege"].(string)
				if e["inherited_from_name"] != nil {
					name += fmt.Sprintf("<%v %v", e["inherited_from_type"], e["inherited_from_name"])
				}
				names = append(names, name)
				continue
			}
			names = append(names, one.(string))
		}
		slices.Sort(names)
		all = append(all, p.(map[string]any)["principal"].(string)+": "+strings.Join(names, " "))
	}
	return strings.Join(all, "; ")
}

func TestSharingTables(t *testing.T) {
	t.Parallel()
	s, uc, _, ada, mei, noam, robot, robotID := newCatalogSite(t)
	if err := s.db.QueryRow(t.Context(), "SELECT application_id::text FROM users WHERE user_id = $1::bigint", robotID).Scan(&robotID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*client{ada, mei, noam, robot} { // so that the catalog knows them
		c.want(200, "GET", ucAPI+"/catalogs", "")
	}
	sales := ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"sales"}`).at("schema_id").(string)
	orders := ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"orders","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/orders"}`).at("table_id").(string)
	const schema, table = "schema/main.sales", "TABLE/main.sales.orders"
	sees := func(c *client, status int) {
		t.Helper()
		c.want(status, "GET", ucAPI+"/tables/main.sales.orders", "")
	}
	key := func(c *client, operation string, status int) {
		t.Helper()
		c.want(status, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", `{"table_id":"`+orders+`","operation":"`+operation+`"}`)
	}

	// Hidden things stay hidden, also here.
	for _, on := range []string{schema, table} {
		mei.want(404, "GET", grantsAPI+on, "")
		mei.want(404, "GET", ucAPI+"/effective-permissions/"+on, "")
		mei.share(404, on, "mei@example.com", "SELECT", "")
	}

	strict[compatible.CatalogUpdatePermissionsResponse](ada.share(200, schema, "mei@example.com", "USE_SCHEMA", ""))
	mei.want(200, "GET", ucAPI+"/schemas/main.sales", "")
	sees(mei, 404)
	got := ada.share(200, table, "mei@example.com", "SELECT", "")
	if got.has() != "mei@example.com: SELECT" {
		t.Errorf("after sharing: %s", got.has())
	}
	ada.share(200, table, "mei@example.com", "SELECT", "") // again is fine
	sees(mei, 200)
	key(mei, "READ", 200)
	key(mei, "READ_WRITE", 403)
	mei.share(403, table, "noam@example.com", "SELECT", "")
	mei.share(403, table, "mei@example.com", "MODIFY MANAGE", "")

	// Everything but MANAGE.
	ada.share(200, table, "mei@example.com", "ALL_PRIVILEGES", "SELECT")
	key(mei, "READ_WRITE", 200)
	mei.share(403, table, "noam@example.com", "SELECT", "")
	mei.want(403, "DELETE", ucAPI+"/tables/main.sales.orders", "")
	mei.want(403, "PATCH", ucAPI+"/tables/main.sales.orders", `{"owner":"mei@example.com"}`)

	// MANAGE shares, and shows no data by itself.
	ada.share(200, table, "mei@example.com", "MANAGE", "ALL_PRIVILEGES")
	key(mei, "READ", 403)
	mei.share(200, table, robotID, "SELECT", "")
	mei.share(403, schema, "noam@example.com", "USE_SCHEMA", "")
	ada.share(200, schema, robotID, "MODIFY", "")
	if got := mei.want(200, "GET", ucAPI+"/effective-permissions/"+table, "").has(); strings.Contains(got, "MODIFY") || !strings.Contains(got, robotID+": SELECT") || !strings.Contains(got, "USE_SCHEMA<SCHEMA") {
		t.Errorf("on the table and above it, Mei sees %s", got)
	}
	if got := mei.want(200, "GET", ucAPI+"/effective-permissions/"+table+"?principal="+robotID, "").has(); got != robotID+": SELECT" {
		t.Errorf("of the service account, Mei sees %s", got)
	}
	ada.share(200, schema, robotID, "", "MODIFY")
	if got := mei.want(200, "GET", grantsAPI+table, ""); got.has() != robotID+": SELECT; mei@example.com: MANAGE" && got.has() != "mei@example.com: MANAGE; "+robotID+": SELECT" {
		t.Errorf("whoever manages it sees %s", got.has())
	}

	// Through a group, from above, and the end of both.
	ada.share(200, schema, "account users", "SELECT USE_SCHEMA", "")
	sees(noam, 200)
	key(noam, "READ", 200)
	effective := noam.want(200, "GET", ucAPI+"/effective-permissions/"+table, "")
	strict[compatible.CatalogEffectivePermissionsList](effective)
	if want := "account users: SELECT<SCHEMA main.sales USE_CATALOG<CATALOG main USE_SCHEMA<SCHEMA main.sales"; effective.has() != want {
		t.Errorf("Noam has %s, not %s", effective.has(), want)
	}
	all := noam.want(200, "GET", grantsAPI+table, "")
	strict[compatible.CatalogGetPermissionsResponse](all)
	if all.has() != "" {
		t.Errorf("Noam sees rights of others: %s", all.has())
	}
	for _, name := range []string{"ada@example.com", "nobody@example.com", "admins", "no-such-group"} {
		if got := noam.want(403, "GET", grantsAPI+table+"?principal="+name, "").at("message"); got != "You can ask only about yourself and your groups." {
			t.Errorf("about %s, Noam hears %v", name, got)
		}
	}
	noam.want(200, "GET", grantsAPI+table+"?principal=noam@example.com", "")
	noam.want(200, "GET", grantsAPI+table+"?principal=users", "")
	if got := ada.want(200, "GET", ucAPI+"/effective-permissions/"+table+"?principal=mei@example.com", "").has(); !strings.Contains(got, "mei@example.com: MANAGE USE_SCHEMA<SCHEMA main.sales") || !strings.Contains(got, "account users: ") || strings.Contains(got, robotID) {
		t.Errorf("Mei has %s", got)
	}
	if got := ada.want(200, "GET", grantsAPI+schema+"?principal=users", "").has(); got != "account users: SELECT USE_SCHEMA" {
		t.Errorf("everyone has %s", got)
	}
	ada.share(200, table, "users", "", "SELECT") // it comes from the schema, so it stays
	sees(noam, 200)
	ada.share(200, schema, "users", "", "SELECT USE_SCHEMA")
	sees(noam, 404)
	key(noam, "READ", 404)

	// A page has whole principals.
	ada.share(200, schema, "noam@example.com", "USE_SCHEMA SELECT", "")
	first := ada.want(200, "GET", grantsAPI+schema+"?max_results=1", "")
	second := ada.want(200, "GET", grantsAPI+schema+"?max_results=1&page_token="+first.at("next_page_token").(string), "")
	if first.has() != "mei@example.com: USE_SCHEMA" || second.has() != "noam@example.com: SELECT USE_SCHEMA" || second.at("next_page_token") != nil {
		t.Errorf("pages = %v, %v", first.body, second.body)
	}

	// An owner, and an owner above.
	ada.want(200, "PATCH", ucAPI+"/schemas/main.sales", `{"owner":"noam@example.com"}`)
	noamID := noam.want(200, "GET", scimPath+"Me", "").at("id").(string)
	var from, to string
	if err := s.db.QueryRow(t.Context(), "SELECT changes->0->>'changedFrom', changes->0->>'changedTo' FROM audit_entries WHERE object_type = 'catalog_owner' AND object_name = 'main.sales'").Scan(&from, &to); err != nil || from != s.ada || to != noamID {
		t.Errorf("the history says that the owner went from %q to %q: %v", from, to, err)
	}
	noam.share(200, table, "mei@example.com", "", "MANAGE")
	mei.want(404, "GET", grantsAPI+table, "")
	noam.share(403, "catalog/main", "noam@example.com", "MANAGE", "")

	// The history has it, and a removed account doesn't come back with its rights.
	ada.share(200, table, "mei@example.com", "SELECT", "")
	sees(mei, 200)
	var events int
	if err := s.db.QueryRow(t.Context(), "SELECT count(*) FROM audit_entries WHERE object_type = 'catalog_grants'").Scan(&events); err != nil || events < 10 {
		t.Errorf("the history has %d changes: %v", events, err)
	}
	ada.want(204, "DELETE", scimPath+"Users/"+s.mei, "")
	var left int
	if err := s.db.QueryRow(t.Context(), "SELECT count(*) FROM catalog_grants g JOIN users u USING (user_id) WHERE u.email = 'mei@example.com'").Scan(&left); err != nil || left != 0 {
		t.Errorf("a removed account has %d rights: %v", left, err)
	}
	ada.want(201, "POST", scimPath+"Users", `{"userName":"mei@example.com","displayName":"Mei Tanaka","active":true}`)
	uc.mu.Lock()
	again := *uc.users["mei@example.com"]
	uc.mu.Unlock()
	above := []any{map[string]any{"id": "cat-main", "type": "CATALOG", "name": "main", "parents": []any{}}}
	on := map[string]any{"id": orders, "type": "TABLE", "name": "orders", "parents": append([]any{map[string]any{"id": sales, "type": "SCHEMA", "name": "sales", "parents": above}}, above...)}
	if uc.askOPA(&again, "SELECT", on) {
		t.Error("an account that was removed and made again has its old right")
	}
	ada.share(200, table, "mei@example.com", "SELECT", "")
	if !uc.askOPA(&again, "SELECT", on) {
		t.Error("it can't get a new right, so the check before proves nothing")
	}
}

func TestRightsThatDontExist(t *testing.T) {
	t.Parallel()
	_, uc, _, ada, mei, noam, _, _ := newCatalogSite(t)
	mei.want(200, "GET", ucAPI+"/catalogs", "")
	ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"sales"}`)
	ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"orders","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/orders"}`)
	const table = "table/main.sales.orders"
	for _, right := range []string{"CREATE_TABLE", "USE_SCHEMA", "BROWSE", "APPLY_TAG", "OWNER", "MADE_UP"} {
		if got := ada.share(400, table, "mei@example.com", right, ""); !strings.Contains(fmt.Sprint(got.at("message")), right) {
			t.Errorf("%s: %v", right, got.body)
		}
	}
	// All or nothing.
	ada.want(400, "PATCH", grantsAPI+table, `{"changes":[{"principal":"mei@example.com","add":["SELECT"]},{"principal":"nobody@example.com","add":["SELECT"]}]}`)
	if got := ada.want(200, "GET", grantsAPI+table, "").has(); got != "" {
		t.Errorf("half of a refused request counts: %s", got)
	}
	ada.share(400, table, "", "SELECT", "")
	ada.share(400, table, "mei@example.com", "SELECT", "SELECT")
	ada.share(404, "table/main.sales.missing", "mei@example.com", "SELECT", "")
	ada.want(400, "GET", grantsAPI+"volume/main.sales.x", "")
	ada.want(400, "GET", grantsAPI+table+"?principal=nobody", "")
	ada.want(400, "GET", grantsAPI+table+"?page_token=x", "")

	// A name means one thing.
	ada.want(201, "POST", scimPath+"Groups", `{"displayName":"zoe@example.com"}`)
	ada.share(200, table, "zoe@example.com", "SELECT", "")
	ada.want(201, "POST", scimPath+"Users", `{"userName":"zoe@example.com","displayName":"Zoe Lind"}`)
	ada.share(400, table, "zoe@example.com", "", "SELECT")
	ada.want(409, "POST", scimPath+"Groups", `{"displayName":"Account Users"}`)

	// Everyone may use main.
	if got := noam.want(200, "GET", grantsAPI+"catalog/main", "").has(); got != "account users: USE_CATALOG" {
		t.Errorf("main says %s", got)
	}
	ada.share(400, "catalog/main", "account users", "", "USE_CATALOG")

	// Only administrators let others make catalogs.
	store := "metastore/" + uc.metastoreID
	mei.share(403, store, "mei@example.com", "CREATE_CATALOG", "")
	ada.share(200, store, "mei@example.com", "CREATE_CATALOG", "")
	mei.want(200, "POST", ucAPI+"/catalogs", `{"name":"mine"}`)
	if got := ada.want(200, "GET", ucAPI+"/effective-permissions/"+table+"?principal=mei@example.com", "").has(); got != "account users: USE_CATALOG<CATALOG main" {
		t.Errorf("on a table, Mei has %s", got)
	}
	ada.want(404, "GET", grantsAPI+"metastore/other", "")
}

// The catalog doesn't say who made an unfinished table. So only those who could open
// everything in the schema anyway may touch one.
func TestUnfinishedTables(t *testing.T) {
	t.Parallel()
	_, uc, _, ada, mei, noam, _, _ := newCatalogSite(t)
	mei.want(200, "GET", ucAPI+"/catalogs", "")
	noam.want(200, "GET", ucAPI+"/catalogs", "")
	id := ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"team"}`).at("schema_id").(string)
	const schema = "schema/main.team"
	ada.share(400, schema, "mei@example.com", "CREATE_TABLE", "")
	ada.share(200, schema, "mei@example.com", "ALL_PRIVILEGES", "")
	above := []any{map[string]any{"id": "cat-main", "type": "CATALOG", "name": "main", "parents": []any{}}}
	team := map[string]any{"id": id, "type": "SCHEMA", "name": "team", "parents": above}
	unfinished := map[string]any{"id": "staged-1", "type": "TABLE", "name": "new", "parents": append([]any{team}, above...)}
	may := func(email, right string, on map[string]any, want bool) {
		t.Helper()
		uc.mu.Lock()
		u := *uc.users[email]
		uc.mu.Unlock()
		if got := uc.askOPA(&u, right, on); got != want {
			t.Errorf("%s, %s on %v: %v", email, right, on["name"], got)
		}
	}
	may("mei@example.com", "SELECT", team, true)
	may("mei@example.com", "BROWSE", team, false) // nobody can be given this
	may("mei@example.com", "CREATE_TABLE", team, false)
	may("mei@example.com", "SELECT", unfinished, false)
	may("mei@example.com", "MANAGE", team, false)

	// Only the end counts, not the order.
	order := func(status int, first, second string) {
		t.Helper()
		ada.want(status, "PATCH", grantsAPI+schema, `{"changes":[{"principal":"mei@example.com",`+first+`},{"principal":"mei@example.com",`+second+`}]}`)
	}
	order(200, `"add":["CREATE_TABLE"]`, `"add":["MANAGE"]`)
	order(400, `"add":["CREATE_TABLE"]`, `"remove":["MANAGE"]`)
	may("mei@example.com", "CREATE_TABLE", team, true)
	may("mei@example.com", "SELECT", unfinished, true)
	may("mei@example.com", "OWNER", unfinished, true) // or the catalog gives no key to write it
	may("mei@example.com", "OWNER", team, false)
	ada.share(200, schema, "noam@example.com", "MANAGE", "")
	may("noam@example.com", "SELECT", unfinished, false) // MANAGE alone shows no data
	may("noam@example.com", "OWNER", unfinished, false)
	may("noam@example.com", "CREATE_TABLE", team, false)
	if got := ada.share(400, schema, "noam@example.com", "CREATE_TABLE SELECT", ""); !strings.Contains(fmt.Sprint(got.at("message")), "Add USE_SCHEMA, MODIFY too") {
		t.Errorf("Ada hears %v", got.body)
	}
	ada.share(200, schema, "noam@example.com", "CREATE_TABLE USE_SCHEMA SELECT MODIFY", "")
	may("noam@example.com", "OWNER", unfinished, true)
	ada.share(200, schema, "noam@example.com", "", "SELECT") // one less, and it ends
	may("noam@example.com", "OWNER", unfinished, false)
	may("noam@example.com", "CREATE_TABLE", team, false)
}

// during runs a request while another transaction has made a change and not ended yet. It
// returns once that ended and the request got its status.
func (s *site) during(change, waitsFor string, request func()) {
	s.t.Helper()
	ctx := s.t.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, change); err != nil {
		s.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		request()
	}()
	for waiting := false; !waiting; {
		select {
		case <-done:
			s.t.Fatal("it didn't wait")
		default:
		}
		if err := s.db.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND strpos(query, $1) > 0)", waitsFor).Scan(&waiting); err != nil {
			s.t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.t.Fatal(err)
	}
	<-done
}

func TestSharingWhileARightEnds(t *testing.T) {
	t.Parallel()
	s, _, _, ada, mei, _, _, _ := newCatalogSite(t)
	mei.want(200, "GET", ucAPI+"/catalogs", "")
	ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"sales"}`)
	const schema = "schema/main.sales"
	ada.share(200, schema, "mei@example.com", "MANAGE", "")
	// Someone takes the right away, and Mei tries to give it back to themself.
	s.during(`DO $$ BEGIN
		PERFORM pg_advisory_xact_lock(hashtext('catalog grants'));
		DELETE FROM catalog_grants WHERE privilege = 'MANAGE';
	END $$`, "hashtext('catalog grants')", func() { mei.share(403, schema, "mei@example.com", "MANAGE SELECT", "") })
	if got := ada.want(200, "GET", grantsAPI+schema, "").has(); got != "" {
		t.Errorf("after losing everything, there is %s", got)
	}
	// Someone takes the role of an administrator away, and Mei tries to keep a right.
	if _, err := s.db.Exec(t.Context(), "UPDATE users SET administrator = true WHERE email = 'mei@example.com'"); err != nil {
		t.Fatal(err)
	}
	s.during(`DO $$ BEGIN
		PERFORM pg_advisory_xact_lock(hashtext('account administration'));
		UPDATE users SET administrator = false WHERE email = 'mei@example.com';
	END $$`, "hashtext('account administration')", func() { mei.share(403, schema, "mei@example.com", "MANAGE", "") })
	// Someone removes the account that gets a right.
	s.during("UPDATE users SET removed = true, active = false, password_hash = '' WHERE email = 'mei@example.com'", "NOT removed FOR SHARE",
		func() { ada.share(400, schema, "mei@example.com", "SELECT", "") })
}

// The catalog gives a key to the owner of a table that is or was unfinished, and asks for
// nothing else. So being an owner has to include the use of what is above.
func TestOwnersNeedTheUseOfWhatIsAbove(t *testing.T) {
	t.Parallel()
	_, uc, _, ada, mei, noam, _, _ := newCatalogSite(t)
	mei.want(200, "GET", ucAPI+"/catalogs", "")
	noam.want(200, "GET", ucAPI+"/catalogs", "")
	ada.want(200, "POST", ucAPI+"/catalogs", `{"name":"other"}`)
	uc.mu.Lock()
	catalog := uc.catalogs["other"].ID
	uc.mu.Unlock()
	team := ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"other","name":"team"}`).at("schema_id").(string)
	above := []any{map[string]any{"id": catalog, "type": "CATALOG", "name": "other", "parents": []any{}}}
	schema := map[string]any{"id": team, "type": "SCHEMA", "name": "team", "parents": above}
	table := func(id string) map[string]any {
		return map[string]any{"id": id, "type": "TABLE", "name": "any", "parents": append([]any{schema}, above...)}
	}
	owner := func(email string, on map[string]any, want bool) {
		t.Helper()
		uc.mu.Lock()
		u := *uc.users[email]
		uc.mu.Unlock()
		if got := uc.askOPA(&u, "OWNER", on); got != want {
			t.Errorf("%s as owner of %v: %v", email, on["id"], got)
		}
	}

	// Someone who may make tables.
	ada.share(200, "schema/other.team", "mei@example.com", "ALL_PRIVILEGES MANAGE", "")
	owner("mei@example.com", table("staged-1"), false)
	ada.share(200, "catalog/other", "mei@example.com", "USE_CATALOG", "")
	owner("mei@example.com", table("staged-1"), true)

	// A table that was finished a moment ago isn't taken for an unfinished one.
	orders := ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"other","schema_name":"team","name":"orders","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/other"}`).at("table_id").(string)
	owner("mei@example.com", table(orders), false)

	// The owner of a table.
	ada.want(200, "PATCH", ucAPI+"/tables/other.team.orders", `{"owner":"noam@example.com"}`)
	owner("noam@example.com", table(orders), false)
	ada.share(200, "catalog/other", "noam@example.com", "USE_CATALOG", "")
	owner("noam@example.com", table(orders), false)
	ada.share(200, "schema/other.team", "noam@example.com", "USE_SCHEMA", "")
	owner("noam@example.com", table(orders), true)

	// The owner of a schema.
	ada.want(200, "PATCH", ucAPI+"/schemas/other.team", `{"owner":"noam@example.com"}`)
	owner("noam@example.com", table("staged-1"), true)
	ada.share(200, "catalog/other", "noam@example.com", "", "USE_CATALOG")
	owner("noam@example.com", table("staged-1"), false)
	owner("noam@example.com", table(orders), false)
}
