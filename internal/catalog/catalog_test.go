package catalog

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/store/storetest"
)

func TestMatchLIKE(t *testing.T) {
	t.Parallel()
	cases := []struct {
		pattern, text string
		want          bool
	}{
		{"", "", true},
		{"", "a", false},
		{"%", "", true},
		{"%", "anything", true},
		{"sales%", "sales_2026", true},
		{"sales%", "finance", false},
		{"t_1", "t01", true},
		{"t_1", "t1", false},
		{`a\%b`, "a%b", true},
		{`a\%b`, "axxxb", false},
		{`a\_b`, "a_b", true},
		{`a\_b`, "axb", false},
		{`a\\b`, `a\b`, true},
		{`a\`, `a\`, true},
		{"%_%", "a", true},
		{"%_%", "", false},
		{"%%a%%b%%", "xxayybzz", true},
		{"caf_", "café", true},
	}
	for _, tc := range cases {
		if got := MatchLIKE(tc.pattern, tc.text); got != tc.want {
			t.Errorf("MatchLIKE(%q, %q) = %v, want %v", tc.pattern, tc.text, got, tc.want)
		}
	}
}

func TestNormalizeAndOverlapStorageURL(t *testing.T) {
	t.Parallel()
	good := map[string]string{
		"s3://datawell/ext/orders":  "s3://datawell/ext/orders",
		"S3://DataWell/ext/orders/": "s3://datawell/ext/orders",
		"s3a://bucket/a/b":          "s3a://bucket/a/b",
		"gs://bucket/path":          "gs://bucket/path",
		"abfss://c@acct.dfs/path":   "abfss://c@acct.dfs/path",
		"s3://datawell":             "s3://datawell",
	}
	for in, want := range good {
		got, err := normalizeStorageURL(in)
		if err != nil || got != want {
			t.Errorf("normalizeStorageURL(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	bad := []string{
		"",
		"file:///etc/passwd",
		"file:///secrets",
		"http://files:9000/datawell",
		"/tmp/local",
		"s3://datawell/a/../b",
		"s3://datawell/a/./b",
		"s3://datawell/a/%2e%2e/b",
		"s3://datawell/a%2fb",
		"s3://user:pass@datawell/a",
		"s3://datawell/a?x=1",
		"s3://datawell/a#frag",
		`s3://datawell/a\b`,
	}
	for _, in := range bad {
		if got, err := normalizeStorageURL(in); err == nil {
			t.Errorf("normalizeStorageURL(%q) = %q, want error", in, got)
		}
	}
	if !locationsOverlap("s3://datawell/a", "s3://datawell/a/b") {
		t.Error("parent and child should overlap")
	}
	if !locationsOverlap("s3a://datawell/a", "s3://datawell/a/b") {
		t.Error("s3a and s3 on same bucket/path should overlap")
	}
	if !locationsOverlap("abfs://c@acct.dfs/x", "abfss://c@acct.dfs/x/y") {
		t.Error("abfs and abfss on same path should overlap")
	}
	if !locationUnder("s3a://datawell/ext/orders", "s3://datawell") {
		t.Error("s3a child should be under s3 external location")
	}
	if locationsOverlap("s3://datawell/a", "s3://datawell/ab") {
		t.Error("sibling prefix should not overlap")
	}
}

func TestKeysLoadRotateAndDiscovery(t *testing.T) {
	t.Parallel()
	k1, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	k2, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writePEM := func(name string, priv *rsa.PrivateKey) string {
		der, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p1, p2 := writePEM("k1.pem", k1.Private), writePEM("k2.pem", k2.Private)
	ks, err := LoadKeyFiles(p1, p2)
	if err != nil {
		t.Fatal(err)
	}
	if len(ks.Keys) != 2 || ks.Keys[0].ID != k1.ID || ks.Keys[1].ID != k2.ID {
		t.Fatalf("loaded keys = %+v", ks.Keys)
	}

	// Verify discovery endpoints publish public keys only (both keys during rotation).
	mux := http.NewServeMux()
	ks.DiscoveryRoutes(mux, "http://datawell:8080")

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/.well-known/openid-configuration", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"jwks_uri":"http://datawell:8080/.well-known/jwks.json"`) {
		t.Fatalf("discovery = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/.well-known/jwks.json", nil))
	if rec.Code != 200 {
		t.Fatalf("jwks = %d %s", rec.Code, rec.Body.String())
	}
	// Private key fields must never be published.
	for _, secret := range []string{`"d"`, `"p"`, `"q"`, `"dp"`, `"dq"`, `"qi"`} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("JWKS leaked private field %s", secret)
		}
	}
	var jwks struct {
		Keys []map[string]string `json:"keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &jwks); err != nil || len(jwks.Keys) != 2 {
		t.Fatalf("jwks decode = %v %+v", err, jwks)
	}

	// Verify RS256 token signature with k1's public key.
	now := time.Unix(1800000000, 0)
	tok, err := ks.SignIDToken("http://datawell:8080", DefaultAudience, "ada@example.com", now)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("bad jwt: %s", tok)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&k1.Private.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("signature verify failed: %v", err)
	}
}

func TestClientTokenExternalIDCheckAndPolicyCache(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	adaID, err := auth.AddUser(t.Context(), db, auth.User{Email: "ada@example.com", DisplayName: "Ada", Administrator: true}, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	benID, err := auth.AddUser(t.Context(), db, auth.User{Email: "ben@example.com", DisplayName: "Ben"}, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	var svcID int64
	var appID string
	if err := db.QueryRow(t.Context(), `INSERT INTO users (application_id, display_name, password_hash, active)
		VALUES (gen_random_uuid(), 'Nightly', '', true) RETURNING user_id, application_id::text`).Scan(&svcID, &appID); err != nil {
		t.Fatal(err)
	}

	// Pretend Unity Catalog backend.
	var (
		mu             sync.Mutex
		scimUsers      = map[string]scimUserResource{}
		tableListCalls atomic.Int32
		tokenExchanges atomic.Int32
	)
	// Seed a conflicting SCIM user for ben@example.com with a DIFFERENT external_id!
	activeTrue := true
	scimUsers["ben@example.com"] = scimUserResource{
		ID: "uc-ben", UserName: "ben@example.com", DisplayName: "Imposter", ExternalID: "999999", Active: &activeTrue,
	}

	uc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == authTokens:
			tokenExchanges.Add(1)
			_ = r.ParseForm()
			parts := strings.Split(r.Form.Get("subject_token"), ".")
			payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var claims struct {
				Email string `json:"email"`
			}
			_ = json.Unmarshal(payload, &claims)
			// Return a fake JWT containing exp 1h from now.
			expPayload, _ := json.Marshal(map[string]any{"sub": claims.Email, "exp": time.Now().Add(time.Hour).Unix()})
			ucTok := "hdr." + base64.RawURLEncoding.EncodeToString(expPayload) + ".sig"
			httpapi.JSON(w, 200, map[string]string{"access_token": ucTok})
		case r.Method == http.MethodGet && r.URL.Path == scimUsersPath():
			filter := r.URL.Query().Get("filter")
			mu.Lock()
			var found []scimUserResource
			for email, u := range scimUsers {
				if strings.Contains(strings.ToLower(filter), strings.ToLower(email)) {
					found = append(found, u)
				}
			}
			mu.Unlock()
			httpapi.JSON(w, 200, map[string]any{"Resources": found})
		case r.Method == http.MethodPost && r.URL.Path == scimUsersPath():
			var in struct {
				DisplayName string `json:"displayName"`
				ExternalID  string `json:"externalId"`
				Emails      []struct {
					Value string `json:"value"`
				} `json:"emails"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			em := strings.ToLower(in.Emails[0].Value)
			mu.Lock()
			u := scimUserResource{ID: "uc-" + em, UserName: em, DisplayName: in.DisplayName, ExternalID: in.ExternalID, Active: &activeTrue}
			scimUsers[em] = u
			mu.Unlock()
			httpapi.JSON(w, 201, u)
		case r.Method == http.MethodGet && r.URL.Path == ucPrefix+"/catalogs":
			httpapi.JSON(w, 200, map[string]any{"catalogs": []map[string]any{
				{"id": "cat-main", "name": "main", "owner": "admin"},
				{"id": "cat-MAIN", "name": "MAIN", "owner": "admin"},
			}})
		case r.Method == http.MethodGet && r.URL.Path == ucPrefix+"/schemas":
			httpapi.JSON(w, 200, map[string]any{"schemas": []map[string]any{
				{"schema_id": "sch-sales", "name": "sales", "catalog_name": "main", "owner": "ada@example.com"},
				{"schema_id": "sch-Sales", "name": "Sales", "catalog_name": "main", "owner": strings.ToLower(appID) + ServiceEmailSuffix},
				{"schema_id": "sch-shared", "name": "shared", "catalog_name": "main", "owner": "admin"},
			}})
		case r.Method == http.MethodGet && r.URL.Path == ucPrefix+"/tables":
			tableListCalls.Add(1)
			if r.URL.Query().Get("schema_name") == "sales" {
				httpapi.JSON(w, 200, map[string]any{"tables": []map[string]any{
					{"table_id": "tbl-ada-sales", "name": "orders", "schema_name": "sales", "owner": "ada@example.com"},
				}})
				return
			}
			tables := make([]map[string]any, 100)
			for i := range 100 {
				tables[i] = map[string]any{
					"table_id":    "tbl-" + strconv.Itoa(i),
					"name":        "t" + strconv.Itoa(i),
					"schema_name": "shared",
					"owner":       strings.ToLower(appID) + ServiceEmailSuffix,
				}
			}
			httpapi.JSON(w, 200, map[string]any{"tables": tables})
		default:
			httpapi.JSON(w, 500, map[string]any{"error_code": "INTERNAL", "message": "secret-internal-host.local user=ada@example.com"})
		}
	}))
	defer uc.Close()

	k, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ks, _ := NewKeySet(k)
	now := time.Now()
	client := NewClient(uc.URL, "http://datawell:8080", DefaultAudience, ks, db)
	client.Now = func() time.Time { return now }

	// 1. Ada gets provisioned in SCIM with externalId=adaID and gets a cached UC token.
	tok1, err := client.Token(t.Context(), adaID)
	if err != nil || tok1 == "" {
		t.Fatalf("Token(ada) = (%q, %v)", tok1, err)
	}
	tok2, err := client.Token(t.Context(), adaID)
	if err != nil || tok2 != tok1 {
		t.Fatalf("expected cached token, got (%q, %v)", tok2, err)
	}

	// 2. Service account gets provisioned as <application_id>@service.invalid with externalId=svcID.
	svcTok, err := client.Token(t.Context(), svcID)
	if err != nil || svcTok == "" {
		t.Fatalf("Token(service) = (%q, %v)", svcTok, err)
	}
	mu.Lock()
	gotSvc := scimUsers[strings.ToLower(appID)+ServiceEmailSuffix]
	mu.Unlock()
	if gotSvc.ExternalID != strconv.FormatInt(svcID, 10) {
		t.Fatalf("service account SCIM externalId = %q, want %d", gotSvc.ExternalID, svcID)
	}

	// 3. Mismatched external_id MUST refuse token exchange!
	exBefore := tokenExchanges.Load()
	if _, err := client.Token(t.Context(), benID); err == nil {
		t.Fatal("Token(ben) succeeded despite mismatched external_id in UC")
	}
	if tokenExchanges.Load() != exBefore {
		t.Fatal("token exchange was called despite mismatched external_id")
	}

	// 4. Error translation MUST NOT leak raw UC error message text.
	trErr := client.translateError("testOp", 500, []byte(`{"error_code":"INTERNAL","message":"secret-internal-host.local ada@example.com"}`))
	if strings.Contains(trErr.Error(), "secret-internal-host") || strings.Contains(trErr.Error(), "ada@example.com") {
		t.Fatalf("translated error leaked UC internals: %v", trErr)
	}

	// 5. PolicyHandler: test all decision rules & 5-second schema-wide owner cache!
	askPolicy := func(body any) bool {
		t.Helper()
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		client.PolicyHandler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/data/uc/authz", bytes.NewReader(b)))
		if rec.Code != 200 {
			t.Fatalf("policy status = %d", rec.Code)
		}
		var out opaResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Result.Allow
	}

	// Built-in admin & DataWell's own account: allowed with 0 table lookups.
	if !askPolicy(opaRequest{Input: opaInput{
		Principal: opaPrincipal{Email: "admin"},
		Privilege: "OWNER",
		Resource:  opaResource{ID: "ms-1", Type: "METASTORE"},
	}}) {
		t.Error("built-in admin should be allowed")
	}
	if !askPolicy(opaRequest{Input: opaInput{
		Principal: opaPrincipal{Email: DataWellEmail, ExternalID: DataWellExternalID},
		Privilege: "OWNER",
		Resource:  opaResource{ID: "ms-1", Type: "METASTORE"},
	}}) {
		t.Error("datawell@service.invalid should be allowed without lookup")
	}
	if tableListCalls.Load() != 0 {
		t.Fatalf("expected 0 table lookups for datawell/admin, got %d", tableListCalls.Load())
	}

	// Case-sensitivity checks:
	// - "MAIN" is NOT "main" -> ordinary user denied USE_CATALOG on MAIN.
	svcEmail := strings.ToLower(appID) + ServiceEmailSuffix
	if askPolicy(opaRequest{Input: opaInput{
		Principal: opaPrincipal{Email: svcEmail, ExternalID: strconv.FormatInt(svcID, 10)},
		Privilege: "USE_CATALOG",
		Resource:  opaResource{ID: "cat-MAIN", Type: "CATALOG", Name: "MAIN"},
	}}) {
		t.Fatal("USE_CATALOG on uppercase MAIN must be denied")
	}
	if !askPolicy(opaRequest{Input: opaInput{
		Principal: opaPrincipal{Email: svcEmail, ExternalID: strconv.FormatInt(svcID, 10)},
		Privilege: "USE_CATALOG",
		Resource:  opaResource{ID: "cat-main", Type: "CATALOG", Name: "main"},
	}}) {
		t.Fatal("USE_CATALOG on lowercase main should be allowed")
	}
	// - svcID owns main.Sales (sch-Sales) ONLY, NOT main.sales (sch-sales) -> MUST be denied SELECT on Ada's table in main.sales!
	if askPolicy(opaRequest{Input: opaInput{
		Principal: opaPrincipal{Email: svcEmail, ExternalID: strconv.FormatInt(svcID, 10)},
		Privilege: "SELECT",
		Resource: opaResource{
			ID:   "tbl-ada-sales",
			Type: "TABLE",
			Name: "orders",
			Parents: []opaResource{
				{ID: "sch-sales", Type: "SCHEMA", Name: "sales"},
				{ID: "cat-main", Type: "CATALOG", Name: "main"},
			},
		},
	}}) {
		t.Fatal("owner of main.Sales must NOT be allowed on table in main.sales")
	}
	// Reset tableListCalls after the main.sales lookup above before counting main.shared's 100 checks.
	tableListCalls.Store(0)

	// Schema-wide 5-second owner cache: 100 table questions for svcID in main.shared -> ONLY 1 GET /tables call!
	for i := range 100 {
		if !askPolicy(opaRequest{Input: opaInput{
			Principal: opaPrincipal{Email: svcEmail, ExternalID: strconv.FormatInt(svcID, 10)},
			Privilege: "SELECT",
			Resource: opaResource{
				ID:   "tbl-" + strconv.Itoa(i),
				Type: "TABLE",
				Name: "t" + strconv.Itoa(i),
				Parents: []opaResource{
					{ID: "sch-shared", Type: "SCHEMA", Name: "shared"},
					{ID: "cat-main", Type: "CATALOG", Name: "main"},
				},
			},
		}}) {
			t.Fatalf("owner should be allowed on tbl-%d", i)
		}
	}
	if got := tableListCalls.Load(); got != 1 {
		t.Fatalf("100 table owner checks caused %d UC list calls, want 1", got)
	}

	// Unfinished staging table in main.shared (owned by admin, NOT svcID) -> MUST be denied
	// for OWNER, SELECT, AND MODIFY even with schema-level SELECT/MODIFY/CREATE_TABLE/ALL_PRIVILEGES grants!
	if _, err := db.Exec(t.Context(), `INSERT INTO catalog_grants (securable_type, securable_id, privilege, user_id)
		VALUES ('schema', 'sch-shared', 'SELECT', $1),
		       ('schema', 'sch-shared', 'MODIFY', $1),
		       ('schema', 'sch-shared', 'CREATE_TABLE', $1),
		       ('schema', 'sch-shared', 'ALL_PRIVILEGES', $1)`, svcID); err != nil {
		t.Fatal(err)
	}
	for _, priv := range []string{"OWNER", "SELECT", "MODIFY"} {
		if askPolicy(opaRequest{Input: opaInput{
			Principal: opaPrincipal{Email: svcEmail, ExternalID: strconv.FormatInt(svcID, 10)},
			Privilege: priv,
			Resource: opaResource{
				ID:   "staging-uuid-unfinalized",
				Type: "TABLE",
				Name: "staged_tbl",
				Parents: []opaResource{
					{ID: "sch-shared", Type: "SCHEMA", Name: "shared"},
					{ID: "cat-main", Type: "CATALOG", Name: "main"},
				},
			},
		}}) {
			t.Fatalf("unfinalized staging table in non-owned schema MUST be denied for %s despite schema grants", priv)
		}
	}

	// A table that the list doesn't have may have been finished since, so each of these reads it again.
	if got := tableListCalls.Load(); got != 4 {
		t.Fatalf("three questions about an unfinished table led to %d UC list calls in all, want 4", got)
	}

	// Advancing clock past 5s triggers a fresh list call (check OWNER so it bypasses catalog_grants).
	now = now.Add(6 * time.Second)
	if !askPolicy(opaRequest{Input: opaInput{
		Principal: opaPrincipal{Email: svcEmail, ExternalID: strconv.FormatInt(svcID, 10)},
		Privilege: "OWNER",
		Resource: opaResource{
			ID:   "tbl-0",
			Type: "TABLE",
			Name: "t0",
			Parents: []opaResource{
				{ID: "sch-shared", Type: "SCHEMA", Name: "shared"},
				{ID: "cat-main", Type: "CATALOG", Name: "main"},
			},
		},
	}}) {
		t.Fatal("owner check after TTL expiry should still allow")
	}
	if got := tableListCalls.Load(); got != 5 {
		t.Fatalf("after 6s TTL expiry expected 5 UC list calls, got %d", got)
	}

	// Malformed JSON to PolicyHandler fails closed.
	rec := httptest.NewRecorder()
	client.PolicyHandler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/data/uc/authz", strings.NewReader("{bad")))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"allow":false`) {
		t.Fatalf("malformed policy body = %d %s", rec.Code, rec.Body.String())
	}
}

func TestOwnerCacheInvalidationRaceAndSingleflight(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	k, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ks, _ := NewKeySet(k)

	var (
		mu          sync.Mutex
		currentOwn  = "old@example.com"
		firstEnter  = make(chan struct{})
		releaseFist = make(chan struct{})
		listCalls   atomic.Int32
		repeatLoop  atomic.Bool
		endlessPage atomic.Bool
		pageSeq     atomic.Int32
	)
	uc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == authTokens:
			expPayload, _ := json.Marshal(map[string]any{"sub": DataWellEmail, "exp": time.Now().Add(time.Hour).Unix()})
			ucTok := "hdr." + base64.RawURLEncoding.EncodeToString(expPayload) + ".sig"
			httpapi.JSON(w, 200, map[string]string{"access_token": ucTok})
		case r.Method == http.MethodGet && r.URL.Path == ucPrefix+"/tables":
			if repeatLoop.Load() {
				httpapi.JSON(w, 200, map[string]any{"tables": []any{}, "next_page_token": "loop-forever"})
				return
			}
			if endlessPage.Load() {
				tok := "p-" + strconv.Itoa(int(pageSeq.Add(1)))
				httpapi.JSON(w, 200, map[string]any{"tables": []any{}, "next_page_token": tok})
				return
			}
			n := listCalls.Add(1)
			if n == 1 {
				close(firstEnter)
				<-releaseFist
				httpapi.JSON(w, 200, map[string]any{"tables": []map[string]any{
					{"table_id": "t1", "name": "orders", "owner": "old@example.com"},
				}})
				return
			}
			mu.Lock()
			own := currentOwn
			mu.Unlock()
			httpapi.JSON(w, 200, map[string]any{"tables": []map[string]any{
				{"table_id": "t1", "name": "orders", "owner": own},
			}})
		default:
			httpapi.JSON(w, 404, map[string]string{"error_code": "NOT_FOUND"})
		}
	}))
	defer uc.Close()

	client := NewClient(uc.URL, "http://datawell:8080", DefaultAudience, ks, db)

	// 1. Start leader fetch (blocks in UC) AND a coalesced waiter that stays waiting,
	//    PLUS a second waiter whose context cancels immediately.
	type res struct {
		owner  string
		exists bool
		err    error
	}
	leaderRes := make(chan res, 1)
	go func() {
		own, ex, err := client.tableOwnerByID(t.Context(), "main", "sales", "t1")
		leaderRes <- res{own, ex, err}
	}()
	<-firstEnter

	waiterRes := make(chan res, 1)
	go func() {
		own, ex, err := client.tableOwnerByID(t.Context(), "main", "sales", "t1")
		waiterRes <- res{own, ex, err}
	}()

	// Waiter cancels while leader is in flight -> must return context.Canceled immediately
	// without failing the leader or blocking until releaseFist.
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := client.tableOwnerByID(cancelCtx, "main", "sales", "t1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter err = %v, want context.Canceled", err)
	}

	// 2. Ownership changes and InvalidateOwners() runs BEFORE the in-flight fetch returns!
	mu.Lock()
	currentOwn = "new@example.com"
	mu.Unlock()
	client.InvalidateOwners()

	// Release the stale in-flight fetch; BOTH leader and waiting goroutine MUST re-read
	// and observe "new@example.com" instead of stale "old@example.com"!
	close(releaseFist)
	lr := <-leaderRes
	wr := <-waiterRes
	if lr.err != nil || !lr.exists || lr.owner != "new@example.com" {
		t.Fatalf("leader got (%q, %v, %v), want (\"new@example.com\", true, nil)", lr.owner, lr.exists, lr.err)
	}
	if wr.err != nil || !wr.exists || wr.owner != "new@example.com" {
		t.Fatalf("coalesced waiter got (%q, %v, %v), want (\"new@example.com\", true, nil)", wr.owner, wr.exists, wr.err)
	}

	// 3. The next lookup MUST also see "new@example.com" from cache!
	got, exists, err := client.tableOwnerByID(t.Context(), "main", "sales", "t1")
	if err != nil || !exists || got != "new@example.com" {
		t.Fatalf("post-invalidation lookup = (%q, %v, %v), want (\"new@example.com\", true, nil)", got, exists, err)
	}

	// 4. Repeated next_page_token fails cleanly instead of looping infinitely.
	client.InvalidateOwners()
	repeatLoop.Store(true)
	if _, err := client.listAllTablesAsDataWell(t.Context(), "main", "sales"); err == nil {
		t.Fatal("repeated next_page_token should return an error")
	}

	// 5. Exceeding maxPages (1000 distinct tokens) fails cleanly with an error.
	repeatLoop.Store(false)
	endlessPage.Store(true)
	if _, err := client.listAllTablesAsDataWell(t.Context(), "main", "sales"); err == nil {
		t.Fatal("exceeding maxPages should return an error")
	}
	if gotPages := pageSeq.Load(); gotPages != maxPages {
		t.Fatalf("stopped after %d pages, want %d", gotPages, maxPages)
	}
}

func scimUsersPath() string { return scimUsers }
