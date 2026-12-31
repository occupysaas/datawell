package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/catalog"
)

// TestDatabricksSDKGoCatalog compiles and starts the real DataWell server against
// PostgreSQL and a local Unity Catalog test double, then creates, reads, lists,
// updates, checks existence, gets temporary credentials, and deletes a catalog,
// a schema, and an external table using databricks-sdk-go.
func TestDatabricksSDKGoCatalog(t *testing.T) {
	dbURL := os.Getenv("DATAWELL_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("set DATAWELL_TEST_DATABASE_URL to run live databricks-sdk-go catalog test")
	}

	tmp := t.TempDir()
	bin := filepath.Join(tmp, "datawell")
	build := exec.Command("go", "build", "-o", bin, "./cmd/datawell")
	build.Dir = filepath.Join("..", "..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build datawell: %v\n%s", err, out)
	}

	// Generate an RS256 signing key file for DataWell.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(tmp, "signing-key.pem")
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create an isolated PostgreSQL schema/database via a unique admin user.
	// Use a dedicated admin email unique per run so reusing a test DB stays safe.
	adminEmail := fmt.Sprintf("sdk-cat-%d@example.com", time.Now().UnixNano())
	add := exec.Command(bin, "add-user", "-email", adminEmail, "-name", "SDK Admin", "-admin")
	add.Env = append(os.Environ(), "DATAWELL_DATABASE_URL="+dbURL)
	add.Stdin = strings.NewReader("correct horse battery\n")
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("add-user: %v\n%s", err, out)
	}

	// Start a minimal Unity Catalog stub backing the live DataWell process.
	uc := startLiveUCStub(t)
	defer uc.Close()

	// Pick free local ports for DataWell HTTP and internal policy listener.
	httpAddr := freeLocalAddr(t)
	policyAddr := freeLocalAddr(t)
	issuer := "http://" + httpAddr

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := exec.CommandContext(ctx, bin)
	srv.Env = append(os.Environ(),
		"DATAWELL_DATABASE_URL="+dbURL,
		"DATAWELL_ADDR="+httpAddr,
		"DATAWELL_CATALOG_URL="+uc.URL,
		"DATAWELL_CATALOG_ISSUER="+issuer,
		"DATAWELL_CATALOG_SIGNING_KEY_FILE="+keyFile,
		"DATAWELL_CATALOG_POLICY_ADDR="+policyAddr,
	)
	var srvLogs bytes.Buffer
	srv.Stdout, srv.Stderr = &srvLogs, &srvLogs
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = srv.Wait()
	}()

	baseURL := "http://" + httpAddr
	ready := false
	for range 60 {
		resp, err := http.Get(baseURL + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("datawell did not start:\n%s", srvLogs.String())
	}

	// Sign in and mint an API token for databricks-sdk-go.
	token := signInAndCreateToken(t, baseURL, adminEmail, "correct horse battery")

	w, err := databricks.NewWorkspaceClient(&databricks.Config{
		Host:  baseURL,
		Token: token,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Metastores: Summary & Current.
	ms, err := w.Metastores.Summary(ctx)
	if err != nil || ms.MetastoreId == "" {
		t.Fatalf("Metastores.Summary = (%+v, %v)", ms, err)
	}
	cur, err := w.Metastores.Current(ctx)
	if err != nil || cur.MetastoreId != ms.MetastoreId || cur.WorkspaceId != 1 {
		t.Fatalf("Metastores.Current = (%+v, %v)", cur, err)
	}

	// 2. Catalogs: Create, Get, List, Update, Delete.
	cat, err := w.Catalogs.Create(ctx, catalog.CreateCatalog{Name: "sdk_cat", Comment: "from sdk"})
	if err != nil || cat.Name != "sdk_cat" {
		t.Fatalf("Catalogs.Create = (%+v, %v)", cat, err)
	}
	gotCat, err := w.Catalogs.GetByName(ctx, "sdk_cat")
	if err != nil || gotCat.Comment != "from sdk" {
		t.Fatalf("Catalogs.Get = (%+v, %v)", gotCat, err)
	}
	cats, err := w.Catalogs.ListAll(ctx, catalog.ListCatalogsRequest{})
	if err != nil || len(cats) < 2 {
		t.Fatalf("Catalogs.ListAll = (%+v, %v)", cats, err)
	}
	if _, err := w.Catalogs.Update(ctx, catalog.UpdateCatalog{Name: "sdk_cat", Comment: "updated"}); err != nil {
		t.Fatalf("Catalogs.Update: %v", err)
	}

	// 3. Schemas: Create, Get, List, Update, Delete.
	sch, err := w.Schemas.Create(ctx, catalog.CreateSchema{CatalogName: "sdk_cat", Name: "sdk_sch", Comment: "sch"})
	if err != nil || sch.FullName != "sdk_cat.sdk_sch" {
		t.Fatalf("Schemas.Create = (%+v, %v)", sch, err)
	}
	if _, err := w.Schemas.GetByFullName(ctx, "sdk_cat.sdk_sch"); err != nil {
		t.Fatalf("Schemas.Get: %v", err)
	}
	schs, err := w.Schemas.ListAll(ctx, catalog.ListSchemasRequest{CatalogName: "sdk_cat"})
	if err != nil || len(schs) != 1 {
		t.Fatalf("Schemas.ListAll = (%+v, %v)", schs, err)
	}
	if _, err := w.Schemas.Update(ctx, catalog.UpdateSchema{FullName: "sdk_cat.sdk_sch", Comment: "sch2"}); err != nil {
		t.Fatalf("Schemas.Update: %v", err)
	}

	// 4. Tables: Create (EXTERNAL Delta with empty columns), Get, List, Exists, ListSummaries, Update, TempCreds, Delete.
	tbl, err := w.Tables.Create(ctx, catalog.CreateTableRequest{
		CatalogName:      "sdk_cat",
		SchemaName:       "sdk_sch",
		Name:             "orders",
		TableType:        catalog.TableTypeExternal,
		DataSourceFormat: catalog.DataSourceFormatDelta,
		StorageLocation:  "s3://datawell/sdk/orders",
	})
	if err != nil || tbl.TableId == "" {
		t.Fatalf("Tables.Create = (%+v, %v)", tbl, err)
	}
	if _, err := w.Tables.GetByFullName(ctx, "sdk_cat.sdk_sch.orders"); err != nil {
		t.Fatalf("Tables.Get: %v", err)
	}
	ex, err := w.Tables.ExistsByFullName(ctx, "sdk_cat.sdk_sch.orders")
	if err != nil || !ex.TableExists {
		t.Fatalf("Tables.Exists = (%+v, %v)", ex, err)
	}
	tbls, err := w.Tables.ListAll(ctx, catalog.ListTablesRequest{CatalogName: "sdk_cat", SchemaName: "sdk_sch"})
	if err != nil || len(tbls) != 1 {
		t.Fatalf("Tables.ListAll = (%+v, %v)", tbls, err)
	}
	sums, err := w.Tables.ListSummariesAll(ctx, catalog.ListSummariesRequest{CatalogName: "sdk_cat", TableNamePattern: "ord%"})
	if err != nil || len(sums) != 1 || sums[0].FullName != "sdk_cat.sdk_sch.orders" {
		t.Fatalf("Tables.ListSummariesAll = (%+v, %v)", sums, err)
	}
	if err := w.Tables.Update(ctx, catalog.UpdateTableRequest{FullName: "sdk_cat.sdk_sch.orders", Owner: adminEmail}); err != nil {
		t.Fatalf("Tables.Update: %v", err)
	}
	creds, err := w.TemporaryTableCredentials.GenerateTemporaryTableCredentials(ctx, catalog.GenerateTemporaryTableCredentialRequest{
		TableId:   tbl.TableId,
		Operation: catalog.TableOperationRead,
	})
	if err != nil || creds.AwsTempCredentials == nil || creds.AwsTempCredentials.AccessKeyId == "" {
		t.Fatalf("GenerateTemporaryTableCredentials = (%+v, %v)", creds, err)
	}

	// Grants: Update, Get, GetEffective.
	const orders = "sdk_cat.sdk_sch.orders"
	changed, err := w.Grants.Update(ctx, catalog.UpdatePermissions{SecurableType: "TABLE", FullName: orders, Changes: []catalog.PermissionsChange{
		{Principal: "account users", Add: []catalog.Privilege{catalog.PrivilegeSelect, catalog.PrivilegeModify}},
	}})
	if err != nil || len(changed.PrivilegeAssignments) != 1 {
		t.Fatalf("Grants.Update = (%+v, %v)", changed, err)
	}
	if _, err := w.Grants.Update(ctx, catalog.UpdatePermissions{SecurableType: "TABLE", FullName: orders, Changes: []catalog.PermissionsChange{
		{Principal: "account users", Remove: []catalog.Privilege{catalog.PrivilegeModify}},
	}}); err != nil {
		t.Fatalf("Grants.Update: %v", err)
	}
	granted, err := w.Grants.GetBySecurableTypeAndFullName(ctx, "TABLE", orders)
	if err != nil || len(granted.PrivilegeAssignments) != 1 || len(granted.PrivilegeAssignments[0].Privileges) != 1 || granted.PrivilegeAssignments[0].Privileges[0] != catalog.PrivilegeSelect {
		t.Fatalf("Grants.Get = (%+v, %v)", granted, err)
	}
	effective, err := w.Grants.GetEffectiveBySecurableTypeAndFullName(ctx, "TABLE", orders)
	if err != nil || len(effective.PrivilegeAssignments) != 1 {
		t.Fatalf("Grants.GetEffective = (%+v, %v)", effective, err)
	}

	// 5. Delete table -> schema -> catalog.
	if err := w.Tables.DeleteByFullName(ctx, "sdk_cat.sdk_sch.orders"); err != nil {
		t.Fatalf("Tables.Delete: %v", err)
	}
	if err := w.Schemas.DeleteByFullName(ctx, "sdk_cat.sdk_sch"); err != nil {
		t.Fatalf("Schemas.Delete: %v", err)
	}
	if err := w.Catalogs.DeleteByName(ctx, "sdk_cat"); err != nil {
		t.Fatalf("Catalogs.Delete: %v", err)
	}
}

func freeLocalAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func signInAndCreateToken(t *testing.T, baseURL, email, password string) string {
	t.Helper()
	loginBody, _ := json.Marshal(map[string]string{"email": email, "password": password})
	req, _ := http.NewRequest("POST", baseURL+"/datawell/1/session", bytes.NewReader(loginBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("sign in failed: %v %v", err, resp)
	}
	cookies := resp.Cookies()
	_ = resp.Body.Close()

	tokReq, _ := http.NewRequest("POST", baseURL+"/api/2.0/token/create", strings.NewReader(`{"comment":"sdk-test"}`))
	tokReq.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		tokReq.AddCookie(c)
	}
	tokResp, err := http.DefaultClient.Do(tokReq)
	if err != nil || tokResp.StatusCode != 200 {
		t.Fatalf("token/create failed: %v %v", err, tokResp)
	}
	defer func() { _ = tokResp.Body.Close() }()
	var out struct {
		TokenValue string `json:"token_value"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&out); err != nil || out.TokenValue == "" {
		t.Fatalf("decode token: %v %+v", err, out)
	}
	return out.TokenValue
}

func startLiveUCStub(t *testing.T) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	users := map[string]map[string]any{}
	catalogs := map[string]map[string]any{
		"main": {"id": "cat-main", "name": "main", "full_name": "main", "owner": "admin", "storage_root": "s3://datawell/main", "storage_location": "s3://datawell/main/__unitystorage/catalogs/cat-main"},
	}
	schemas := map[string]map[string]any{}
	tables := map[string]map[string]any{}
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const uc = "/api/2.1/unity-catalog"
		const scim = "/api/1.0/unity-control/scim2/Users"
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/1.0/unity-control/auth/tokens":
			payload, _ := json.Marshal(map[string]any{"sub": "ok", "exp": time.Now().Add(time.Hour).Unix()})
			writeJSON(w, 200, map[string]string{"access_token": "h." + base64.RawURLEncoding.EncodeToString(payload) + ".s"})
		case r.Method == "GET" && r.URL.Path == scim:
			filter := strings.ToLower(r.URL.Query().Get("filter"))
			res := []map[string]any{}
			for em, u := range users {
				if strings.Contains(filter, `"`+em+`"`) {
					res = append(res, u)
				}
			}
			writeJSON(w, 200, map[string]any{"Resources": res})
		case r.Method == "POST" && r.URL.Path == scim:
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			emails := in["emails"].([]any)
			em := strings.ToLower(emails[0].(map[string]any)["value"].(string))
			u := map[string]any{"id": "u-" + em, "userName": em, "displayName": in["displayName"], "externalId": in["externalId"], "active": true, "emails": emails}
			users[em] = u
			writeJSON(w, 201, u)
		case r.Method == "GET" && r.URL.Path == uc+"/metastore_summary":
			writeJSON(w, 200, map[string]any{"metastore_id": "ms-sdk-1"})
		case r.Method == "GET" && r.URL.Path == uc+"/external-locations":
			writeJSON(w, 200, map[string]any{"external_locations": []map[string]any{{"id": "el-1", "name": "storage", "url": "s3://datawell", "owner": "admin"}}})
		case r.Method == "GET" && r.URL.Path == uc+"/catalogs":
			list := make([]map[string]any, 0, len(catalogs))
			for _, c := range catalogs {
				list = append(list, c)
			}
			writeJSON(w, 200, map[string]any{"catalogs": list})
		case r.Method == "POST" && r.URL.Path == uc+"/catalogs":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			n := in["name"].(string)
			in["id"], in["full_name"] = "cat-"+n, n
			catalogs[n] = in
			writeJSON(w, 200, in)
		case strings.HasPrefix(r.URL.Path, uc+"/catalogs/"):
			n, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, uc+"/catalogs/"))
			c := catalogs[n]
			if c == nil {
				writeJSON(w, 404, map[string]string{"error_code": "CATALOG_NOT_FOUND"})
				return
			}
			switch r.Method {
			case "GET":
				writeJSON(w, 200, c)
			case "PATCH":
				var in map[string]any
				_ = json.NewDecoder(r.Body).Decode(&in)
				for k, v := range in {
					c[k] = v
				}
				writeJSON(w, 200, c)
			case "DELETE":
				delete(catalogs, n)
				writeJSON(w, 200, map[string]any{})
			}
		case r.Method == "GET" && r.URL.Path == uc+"/schemas":
			cn := r.URL.Query().Get("catalog_name")
			list := []map[string]any{}
			for _, s := range schemas {
				if s["catalog_name"] == cn {
					list = append(list, s)
				}
			}
			writeJSON(w, 200, map[string]any{"schemas": list})
		case r.Method == "POST" && r.URL.Path == uc+"/schemas":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			fn := in["catalog_name"].(string) + "." + in["name"].(string)
			in["schema_id"], in["full_name"] = "sch-"+fn, fn
			schemas[fn] = in
			writeJSON(w, 200, in)
		case strings.HasPrefix(r.URL.Path, uc+"/schemas/"):
			fn, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, uc+"/schemas/"))
			s := schemas[fn]
			if s == nil {
				writeJSON(w, 404, map[string]string{"error_code": "SCHEMA_NOT_FOUND"})
				return
			}
			switch r.Method {
			case "GET":
				writeJSON(w, 200, s)
			case "PATCH":
				var in map[string]any
				_ = json.NewDecoder(r.Body).Decode(&in)
				for k, v := range in {
					s[k] = v
				}
				writeJSON(w, 200, s)
			case "DELETE":
				delete(schemas, fn)
				writeJSON(w, 200, map[string]any{})
			}
		case r.Method == "GET" && r.URL.Path == uc+"/tables":
			cn, sn := r.URL.Query().Get("catalog_name"), r.URL.Query().Get("schema_name")
			list := []map[string]any{}
			for _, tb := range tables {
				if tb["catalog_name"] == cn && tb["schema_name"] == sn {
					list = append(list, tb)
				}
			}
			writeJSON(w, 200, map[string]any{"tables": list})
		case r.Method == "POST" && r.URL.Path == uc+"/tables":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			fn := in["catalog_name"].(string) + "." + in["schema_name"].(string) + "." + in["name"].(string)
			in["table_id"], in["full_name"] = "tbl-"+fn, fn
			tables[fn] = in
			writeJSON(w, 200, in)
		case strings.HasPrefix(r.URL.Path, uc+"/tables/"):
			fn, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, uc+"/tables/"))
			tb := tables[fn]
			if tb == nil {
				writeJSON(w, 404, map[string]string{"error_code": "TABLE_NOT_FOUND"})
				return
			}
			switch r.Method {
			case "GET":
				writeJSON(w, 200, tb)
			case "PATCH":
				var in map[string]any
				_ = json.NewDecoder(r.Body).Decode(&in)
				for k, v := range in {
					tb[k] = v
				}
				writeJSON(w, 200, tb)
			case "DELETE":
				delete(tables, fn)
				writeJSON(w, 200, map[string]any{})
			}
		case r.Method == "POST" && r.URL.Path == uc+"/temporary-table-credentials":
			writeJSON(w, 200, map[string]any{
				"aws_temp_credentials": map[string]any{"access_key_id": "AKIA1", "secret_access_key": "SEC", "session_token": "TOK"},
				"expiration_time":      time.Now().Add(time.Hour).UnixMilli(),
			})
		default:
			writeJSON(w, 404, map[string]string{"error_code": "NOT_FOUND"})
		}
	}))
}
