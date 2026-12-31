package catalog

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

const (
	// DataWellEmail is the Unity Catalog SCIM address of DataWell's own account.
	DataWellEmail = "datawell@service.invalid"
	// DataWellExternalID is the SCIM externalId of DataWell's own account.
	DataWellExternalID = "datawell"
	// DefaultAudience is the JWT audience Unity Catalog expects.
	DefaultAudience = "datawell-catalog"
	// ServiceEmailSuffix is appended to a service account's application_id in UC.
	ServiceEmailSuffix = "@service.invalid"

	ucPrefix   = "/api/2.1/unity-catalog"
	scimUsers  = "/api/1.0/unity-control/scim2/Users"
	authTokens = "/api/1.0/unity-control/auth/tokens"

	ownerCacheTTL = 5 * time.Second
	maxUCBody     = 8 << 20
	maxPages      = 1000
)

var errObjectNotFound = &httpapi.Error{
	Status:  http.StatusNotFound,
	Code:    "RESOURCE_DOES_NOT_EXIST",
	Message: "The requested catalog object was not found.",
}

// Client talks to Unity Catalog on behalf of DataWell's users and answers its
// permission questions.
type Client struct {
	BaseURL  string
	Issuer   string
	Audience string
	Keys     *KeySet
	DB       *pgxpool.Pool
	HTTP     *http.Client
	Now      func() time.Time

	tokMu  sync.Mutex
	tokens map[string]cachedToken

	ownerMu       sync.Mutex
	ownerGen      uint64
	catalogOwners ownerCacheEntry
	schemaOwners  map[string]ownerCacheEntry
	tableOwners   map[string]tableOwnerEntry
	extLocOwners  ownerCacheEntry
	inflight      map[string]*inflightCall
}

type cachedToken struct {
	accessToken string
	expiresAt   time.Time
}

type ownerMaps struct {
	byID   map[string]string // exact resource ID -> lower(owner)
	byName map[string]string // exact case-sensitive name -> lower(owner)
}

type ownerCacheEntry struct {
	data      ownerMaps
	expiresAt time.Time
}

type tableOwnerEntry struct {
	byID      map[string]string // exact table_id -> lower(owner)
	expiresAt time.Time
}

type inflightCall struct {
	done chan struct{}
	gen  uint64
	data ownerMaps
	err  error
}

// NewClient creates a catalog Client with a non-redirecting HTTP client.
func NewClient(baseURL, issuer, audience string, keys *KeySet, db *pgxpool.Pool) *Client {
	if audience == "" {
		audience = DefaultAudience
	}
	return &Client{
		BaseURL:  strings.TrimSuffix(baseURL, "/"),
		Issuer:   strings.TrimSuffix(issuer, "/"),
		Audience: audience,
		Keys:     keys,
		DB:       db,
		HTTP: &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		Now:          time.Now,
		tokens:       map[string]cachedToken{},
		schemaOwners: map[string]ownerCacheEntry{},
		tableOwners:  map[string]tableOwnerEntry{},
		inflight:     map[string]*inflightCall{},
	}
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (c *Client) audience() string {
	if c.Audience != "" {
		return c.Audience
	}
	return DefaultAudience
}

type accountRow struct {
	ID            int64
	Email         string
	ApplicationID string
	DisplayName   string
	Active        bool
	Removed       bool
	Administrator bool
}

func (a accountRow) catalogEmail() (string, error) {
	if a.ApplicationID != "" {
		return strings.ToLower(a.ApplicationID) + ServiceEmailSuffix, nil
	}
	if a.Email == "" || auth.ReservedEmail(a.Email) {
		return "", httpapi.Fail(http.StatusForbidden, "This account cannot sign in to the catalog.")
	}
	return strings.ToLower(a.Email), nil
}

func (c *Client) loadAccount(ctx context.Context, userID int64) (accountRow, bool, error) {
	var a accountRow
	err := c.DB.QueryRow(ctx, `SELECT user_id, coalesce(email::text, ''), coalesce(application_id::text, ''),
		display_name, active, removed, administrator FROM users WHERE user_id = $1`, userID).
		Scan(&a.ID, &a.Email, &a.ApplicationID, &a.DisplayName, &a.Active, &a.Removed, &a.Administrator)
	if errors.Is(err, pgx.ErrNoRows) {
		return accountRow{}, false, nil
	}
	if err != nil {
		return accountRow{}, false, err
	}
	return a, true, nil
}

// Token returns a Unity Catalog access token for the given DataWell user ID.
// It checks that the account is active, ensures its SCIM account exists with a
// matching external_id before exchanging, and caches the resulting UC token in
// memory until shortly before expiry.
func (c *Client) Token(ctx context.Context, userID int64) (string, error) {
	acct, ok, err := c.loadAccount(ctx, userID)
	if err != nil {
		return "", err
	}
	if !ok || !acct.Active || acct.Removed {
		c.InvalidateToken(userID)
		return "", httpapi.Fail(http.StatusUnauthorized, "Sign in, or send an email address and API token that work.")
	}
	email, err := acct.catalogEmail()
	if err != nil {
		return "", err
	}
	cacheKey := fmt.Sprintf("u:%d:%s", acct.ID, email)
	if tok, hit := c.cachedToken(cacheKey); hit {
		return tok, nil
	}
	if err := c.ensureUCUser(ctx, acct.ID, email, acct.DisplayName); err != nil {
		return "", err
	}
	return c.exchangeToken(ctx, cacheKey, email)
}

// InvalidateToken drops any cached Unity Catalog tokens for userID.
func (c *Client) InvalidateToken(userID int64) {
	prefix := fmt.Sprintf("u:%d:", userID)
	c.tokMu.Lock()
	for k := range c.tokens {
		if strings.HasPrefix(k, prefix) {
			delete(c.tokens, k)
		}
	}
	c.tokMu.Unlock()
}

// InvalidateOwners clears the 5-second ownership cache immediately so changes
// made through DataWell count at once. Bumping ownerGen and detaching any
// in-flight fetches prevents a pre-invalidation list call from repopulating
// the cache with stale ownership.
func (c *Client) InvalidateOwners() {
	c.ownerMu.Lock()
	c.ownerGen++
	c.catalogOwners = ownerCacheEntry{}
	clear(c.schemaOwners)
	clear(c.tableOwners)
	c.extLocOwners = ownerCacheEntry{}
	c.inflight = map[string]*inflightCall{}
	c.ownerMu.Unlock()
}

func (c *Client) cachedToken(key string) (string, bool) {
	now := c.now()
	c.tokMu.Lock()
	defer c.tokMu.Unlock()
	if c.tokens == nil {
		return "", false
	}
	entry, ok := c.tokens[key]
	if !ok || !now.Before(entry.expiresAt.Add(-2*time.Minute)) {
		return "", false
	}
	return entry.accessToken, true
}

func (c *Client) datawellToken(ctx context.Context) (string, error) {
	const key = "dw"
	if tok, hit := c.cachedToken(key); hit {
		return tok, nil
	}
	return c.exchangeToken(ctx, key, DataWellEmail)
}

func (c *Client) exchangeToken(ctx context.Context, cacheKey, email string) (string, error) {
	now := c.now()
	idToken, err := c.Keys.SignIDToken(c.Issuer, c.audience(), email, now)
	if err != nil {
		return "", fmt.Errorf("sign catalog identity token: %w", err)
	}
	form := url.Values{
		"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
		"subject_token_type":   {"urn:ietf:params:oauth:token-type:id_token"},
		"subject_token":        {idToken},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+authTokens, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		slog.Warn("catalog token exchange unreachable", "error", err)
		return "", &httpapi.Error{Status: http.StatusServiceUnavailable, Code: "TEMPORARILY_UNAVAILABLE", Message: "The catalog is not reachable right now."}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxUCBody))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", c.translateError("tokenExchange", resp.StatusCode, raw)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		return "", &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned an invalid sign-in response."}
	}
	exp := parseJWTExp(out.AccessToken, now.Add(50*time.Minute))
	c.tokMu.Lock()
	if c.tokens == nil {
		c.tokens = map[string]cachedToken{}
	}
	c.tokens[cacheKey] = cachedToken{accessToken: out.AccessToken, expiresAt: exp}
	c.tokMu.Unlock()
	return out.AccessToken, nil
}

func parseJWTExp(tok string, fallback time.Time) time.Time {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return fallback
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return fallback
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp <= 0 {
		return fallback
	}
	return time.Unix(claims.Exp, 0)
}

type scimUserResource struct {
	ID          string `json:"id"`
	UserName    string `json:"userName"`
	DisplayName string `json:"displayName"`
	ExternalID  string `json:"externalId"`
	Active      *bool  `json:"active"`
	Emails      []struct {
		Value   string `json:"value"`
		Primary bool   `json:"primary"`
	} `json:"emails"`
}

// ensureUCUser checks Unity Catalog's SCIM record for email BEFORE exchanging a
// token. If the account already exists, its externalId MUST match DataWell's
// user ID; otherwise sign-in is refused. If it does not exist, DataWell creates
// it with its own account.
func (c *Client) ensureUCUser(ctx context.Context, userID int64, email, displayName string) error {
	wantExt := strconv.FormatInt(userID, 10)
	dwTok, err := c.datawellToken(ctx)
	if err != nil {
		return err
	}
	found, err := c.findSCIMUser(ctx, dwTok, email)
	if err != nil {
		return err
	}
	if found != nil {
		return c.verifyAndReactivateSCIMUser(ctx, dwTok, found, wantExt, email, displayName)
	}
	// Not in Unity Catalog yet: create via SCIM with externalId = DataWell user_id.
	if displayName == "" {
		displayName = email
	}
	body := map[string]any{
		"displayName": displayName,
		"externalId":  wantExt,
		"emails":      []map[string]any{{"value": email, "primary": true}},
	}
	status, raw, err := c.doRaw(ctx, http.MethodPost, scimUsers, dwTok, body)
	if err != nil {
		return err
	}
	if status == http.StatusOK || status == http.StatusCreated {
		return nil
	}
	if status == http.StatusConflict {
		// Concurrent creation race: re-read and verify externalId matches.
		found, err = c.findSCIMUser(ctx, dwTok, email)
		if err != nil {
			return err
		}
		if found != nil {
			return c.verifyAndReactivateSCIMUser(ctx, dwTok, found, wantExt, email, displayName)
		}
	}
	return c.translateError("scimCreateUser", status, raw)
}

func (c *Client) verifyAndReactivateSCIMUser(ctx context.Context, dwTok string, found *scimUserResource, wantExt, email, displayName string) error {
	if found.ExternalID != wantExt {
		slog.Error("catalog user external_id mismatch; refusing token exchange",
			"user_id", wantExt, "catalog_external_id_present", found.ExternalID != "")
		return httpapi.Fail(http.StatusForbidden, "This account does not match the existing catalog account for that address.")
	}
	if found.Active != nil && !*found.Active {
		if displayName == "" {
			displayName = found.DisplayName
		}
		if displayName == "" {
			displayName = email
		}
		body := map[string]any{
			"id":          found.ID,
			"displayName": displayName,
			"externalId":  wantExt,
			"active":      true,
			"emails":      []map[string]any{{"value": email, "primary": true}},
		}
		status, raw, err := c.doRaw(ctx, http.MethodPut, scimUsers+"/"+url.PathEscape(found.ID), dwTok, body)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return c.translateError("scimReactivateUser", status, raw)
		}
	}
	return nil
}

func (c *Client) findSCIMUser(ctx context.Context, dwTok, email string) (*scimUserResource, error) {
	escaped := strings.ReplaceAll(strings.ReplaceAll(email, `\`, `\\`), `"`, `\"`)
	filter := fmt.Sprintf(`userName eq "%s"`, escaped)
	q := url.Values{"filter": {filter}}
	status, raw, err := c.doRaw(ctx, http.MethodGet, scimUsers+"?"+q.Encode(), dwTok, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, c.translateError("scimFindUser", status, raw)
	}
	var list struct {
		Resources []scimUserResource `json:"Resources"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	for i := range list.Resources {
		r := &list.Resources[i]
		if strings.EqualFold(r.UserName, email) {
			return r, nil
		}
		for _, em := range r.Emails {
			if strings.EqualFold(em.Value, email) {
				return r, nil
			}
		}
	}
	return nil, nil
}

func (c *Client) doRaw(ctx context.Context, method, path, token string, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		slog.Warn("catalog request unreachable", "method", method, "error", err)
		return 0, nil, &httpapi.Error{Status: http.StatusServiceUnavailable, Code: "TEMPORARILY_UNAVAILABLE", Message: "The catalog is not reachable right now."}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxUCBody))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, raw, nil
}

type ucErrorBody struct {
	ErrorCode string `json:"error_code"`
	Message   string `json:"message"`
}

// translateError logs ONLY operation, HTTP status, and UC error code (never UC's
// message text, which can contain internal addresses or user emails) and returns
// an httpapi.Error in DataWell's format.
func (c *Client) translateError(op string, status int, raw []byte) error {
	var parsed ucErrorBody
	_ = json.Unmarshal(raw, &parsed)
	slog.Warn("catalog request failed", "operation", op, "status", status, "error_code", parsed.ErrorCode)
	switch {
	case status == http.StatusBadRequest || parsed.ErrorCode == "INVALID_ARGUMENT":
		return &httpapi.Error{Status: http.StatusBadRequest, Code: "INVALID_PARAMETER_VALUE", Message: "The request is not valid for this operation."}
	case status == http.StatusUnauthorized || parsed.ErrorCode == "UNAUTHENTICATED":
		return &httpapi.Error{Status: http.StatusUnauthorized, Code: "UNAUTHENTICATED", Message: "Sign in again to use the catalog."}
	case status == http.StatusForbidden || parsed.ErrorCode == "PERMISSION_DENIED":
		return &httpapi.Error{Status: http.StatusForbidden, Code: "PERMISSION_DENIED", Message: "You do not have permission for this operation."}
	case status == http.StatusNotFound || strings.HasSuffix(parsed.ErrorCode, "_NOT_FOUND") || parsed.ErrorCode == "NOT_FOUND":
		return errObjectNotFound
	case status == http.StatusConflict || strings.HasSuffix(parsed.ErrorCode, "_ALREADY_EXISTS") || parsed.ErrorCode == "ALREADY_EXISTS":
		return &httpapi.Error{Status: http.StatusConflict, Code: "RESOURCE_ALREADY_EXISTS", Message: "An object with that name already exists."}
	case status == http.StatusServiceUnavailable || parsed.ErrorCode == "UNAVAILABLE":
		return &httpapi.Error{Status: http.StatusServiceUnavailable, Code: "TEMPORARILY_UNAVAILABLE", Message: "The catalog is not reachable right now."}
	default:
		return &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog could not complete the request."}
	}
}

// --- DataWell-account metadata & 5-second owner cache helpers ---

type ucCatalogSummary struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Owner           string `json:"owner"`
	StorageRoot     string `json:"storage_root"`
	StorageLocation string `json:"storage_location"`
}

type ucSchemaSummary struct {
	SchemaID        string `json:"schema_id"`
	CatalogName     string `json:"catalog_name"`
	Name            string `json:"name"`
	FullName        string `json:"full_name"`
	Owner           string `json:"owner"`
	StorageRoot     string `json:"storage_root"`
	StorageLocation string `json:"storage_location"`
}

type ucTableSummary struct {
	TableID         string `json:"table_id"`
	CatalogName     string `json:"catalog_name"`
	SchemaName      string `json:"schema_name"`
	Name            string `json:"name"`
	FullName        string `json:"full_name"`
	Owner           string `json:"owner"`
	StorageLocation string `json:"storage_location"`
}

type ucExternalLocation struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	Owner string `json:"owner"`
}

func (c *Client) listExternalLocationsAsDataWell(ctx context.Context) ([]ucExternalLocation, error) {
	tok, err := c.datawellToken(ctx)
	if err != nil {
		return nil, err
	}
	var all []ucExternalLocation
	pageToken := ""
	seen := map[string]bool{}
	for pages := 0; pages < maxPages; pages++ {
		q := url.Values{"max_results": {"100"}}
		if pageToken != "" {
			q.Set("page_token", pageToken)
		}
		status, raw, err := c.doRaw(ctx, http.MethodGet, ucPrefix+"/external-locations?"+q.Encode(), tok, nil)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, c.translateError("listExternalLocations", status, raw)
		}
		var page struct {
			Locations     []ucExternalLocation `json:"external_locations"`
			NextPageToken string               `json:"next_page_token"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Locations...)
		if page.NextPageToken == "" {
			return all, nil
		}
		if seen[page.NextPageToken] {
			return nil, &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned a repeated page token."}
		}
		seen[page.NextPageToken] = true
		pageToken = page.NextPageToken
	}
	return nil, &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned too many pages."}
}

func (c *Client) listAllCatalogsAsDataWell(ctx context.Context) ([]ucCatalogSummary, error) {
	tok, err := c.datawellToken(ctx)
	if err != nil {
		return nil, err
	}
	var all []ucCatalogSummary
	pageToken := ""
	seen := map[string]bool{}
	for pages := 0; pages < maxPages; pages++ {
		q := url.Values{"max_results": {"100"}}
		if pageToken != "" {
			q.Set("page_token", pageToken)
		}
		status, raw, err := c.doRaw(ctx, http.MethodGet, ucPrefix+"/catalogs?"+q.Encode(), tok, nil)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, c.translateError("listCatalogsInternal", status, raw)
		}
		var page struct {
			Catalogs      []ucCatalogSummary `json:"catalogs"`
			NextPageToken string             `json:"next_page_token"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Catalogs...)
		if page.NextPageToken == "" {
			return all, nil
		}
		if seen[page.NextPageToken] {
			return nil, &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned a repeated page token."}
		}
		seen[page.NextPageToken] = true
		pageToken = page.NextPageToken
	}
	return nil, &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned too many pages."}
}

func (c *Client) listAllSchemasAsDataWell(ctx context.Context, catalogName string) ([]ucSchemaSummary, error) {
	tok, err := c.datawellToken(ctx)
	if err != nil {
		return nil, err
	}
	var all []ucSchemaSummary
	pageToken := ""
	seen := map[string]bool{}
	for pages := 0; pages < maxPages; pages++ {
		q := url.Values{"catalog_name": {catalogName}, "max_results": {"100"}}
		if pageToken != "" {
			q.Set("page_token", pageToken)
		}
		status, raw, err := c.doRaw(ctx, http.MethodGet, ucPrefix+"/schemas?"+q.Encode(), tok, nil)
		if err != nil {
			return nil, err
		}
		if status == http.StatusNotFound {
			return nil, nil
		}
		if status != http.StatusOK {
			return nil, c.translateError("listSchemasInternal", status, raw)
		}
		var page struct {
			Schemas       []ucSchemaSummary `json:"schemas"`
			NextPageToken string            `json:"next_page_token"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Schemas...)
		if page.NextPageToken == "" {
			return all, nil
		}
		if seen[page.NextPageToken] {
			return nil, &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned a repeated page token."}
		}
		seen[page.NextPageToken] = true
		pageToken = page.NextPageToken
	}
	return nil, &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned too many pages."}
}

func (c *Client) listAllTablesAsDataWell(ctx context.Context, catalogName, schemaName string) ([]ucTableSummary, error) {
	tok, err := c.datawellToken(ctx)
	if err != nil {
		return nil, err
	}
	var all []ucTableSummary
	pageToken := ""
	seen := map[string]bool{}
	for pages := 0; pages < maxPages; pages++ {
		q := url.Values{"catalog_name": {catalogName}, "schema_name": {schemaName}, "max_results": {"100"}}
		if pageToken != "" {
			q.Set("page_token", pageToken)
		}
		status, raw, err := c.doRaw(ctx, http.MethodGet, ucPrefix+"/tables?"+q.Encode(), tok, nil)
		if err != nil {
			return nil, err
		}
		if status == http.StatusNotFound {
			return nil, nil
		}
		if status != http.StatusOK {
			return nil, c.translateError("listTablesInternal", status, raw)
		}
		var page struct {
			Tables        []ucTableSummary `json:"tables"`
			NextPageToken string           `json:"next_page_token"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Tables...)
		if page.NextPageToken == "" {
			return all, nil
		}
		if seen[page.NextPageToken] {
			return nil, &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned a repeated page token."}
		}
		seen[page.NextPageToken] = true
		pageToken = page.NextPageToken
	}
	return nil, &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned too many pages."}
}

// runSingleflight coalesces concurrent cache-fill calls for the same key.
// Waiters honor ctx.Done(), while the shared fetch runs detached from the
// leader's cancellation with a 4-second timeout so one canceled request cannot
// fail other waiters. If InvalidateOwners() runs while a request is waiting,
// the stale pre-invalidation result is neither cached nor returned; the waiter
// re-reads fresh ownership immediately.
func (c *Client) runSingleflight(
	ctx context.Context,
	key string,
	fetch func(context.Context) (ownerMaps, error),
	store func(ownerMaps),
) (ownerMaps, error) {
	for range 3 {
		c.ownerMu.Lock()
		if c.inflight == nil {
			c.inflight = map[string]*inflightCall{}
		}
		gen := c.ownerGen
		call, joined := c.inflight[key]
		if !joined {
			call = &inflightCall{done: make(chan struct{}), gen: gen}
			c.inflight[key] = call
			c.ownerMu.Unlock()

			go func() {
				fillCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
				defer cancel()
				data, err := fetch(fillCtx)
				c.ownerMu.Lock()
				if err == nil && c.ownerGen == gen {
					store(data)
				}
				call.data = data
				call.err = err
				close(call.done)
				if c.inflight[key] == call {
					delete(c.inflight, key)
				}
				c.ownerMu.Unlock()
			}()
		} else {
			c.ownerMu.Unlock()
		}

		select {
		case <-call.done:
			if call.err != nil {
				return ownerMaps{}, call.err
			}
			c.ownerMu.Lock()
			currentGen := c.ownerGen
			c.ownerMu.Unlock()
			if currentGen != call.gen {
				// Ownership was invalidated while waiting; re-read fresh data.
				continue
			}
			return call.data, nil
		case <-ctx.Done():
			return ownerMaps{}, ctx.Err()
		}
	}
	return ownerMaps{}, &httpapi.Error{Status: http.StatusServiceUnavailable, Code: "TEMPORARILY_UNAVAILABLE", Message: "The catalog ownership changed while checking permissions."}
}

func (c *Client) loadCatalogOwners(ctx context.Context) (ownerMaps, error) {
	now := c.now()
	c.ownerMu.Lock()
	if now.Before(c.catalogOwners.expiresAt) {
		data := c.catalogOwners.data
		c.ownerMu.Unlock()
		return data, nil
	}
	c.ownerMu.Unlock()

	return c.runSingleflight(ctx, "cat", func(fillCtx context.Context) (ownerMaps, error) {
		cats, err := c.listAllCatalogsAsDataWell(fillCtx)
		if err != nil {
			return ownerMaps{}, err
		}
		byID := make(map[string]string, len(cats))
		byName := make(map[string]string, len(cats))
		for _, cat := range cats {
			own := strings.ToLower(cat.Owner)
			if cat.ID != "" {
				byID[cat.ID] = own
			}
			if cat.Name != "" {
				byName[cat.Name] = own
			}
		}
		return ownerMaps{byID: byID, byName: byName}, nil
	}, func(data ownerMaps) {
		c.catalogOwners = ownerCacheEntry{data: data, expiresAt: c.now().Add(ownerCacheTTL)}
	})
}

func (c *Client) catalogOwnerByID(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	data, err := c.loadCatalogOwners(ctx)
	if err != nil {
		return "", err
	}
	return data.byID[id], nil
}

func (c *Client) catalogOwnerByName(ctx context.Context, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	data, err := c.loadCatalogOwners(ctx)
	if err != nil {
		return "", err
	}
	return data.byName[name], nil
}

func (c *Client) loadSchemaOwners(ctx context.Context, catalogName string) (ownerMaps, error) {
	now := c.now()
	c.ownerMu.Lock()
	if entry, ok := c.schemaOwners[catalogName]; ok && now.Before(entry.expiresAt) {
		data := entry.data
		c.ownerMu.Unlock()
		return data, nil
	}
	c.ownerMu.Unlock()

	return c.runSingleflight(ctx, "sch:"+catalogName, func(fillCtx context.Context) (ownerMaps, error) {
		schemas, err := c.listAllSchemasAsDataWell(fillCtx, catalogName)
		if err != nil {
			return ownerMaps{}, err
		}
		byID := make(map[string]string, len(schemas))
		byName := make(map[string]string, len(schemas))
		for _, s := range schemas {
			own := strings.ToLower(s.Owner)
			if s.SchemaID != "" {
				byID[s.SchemaID] = own
			}
			if s.Name != "" {
				byName[s.Name] = own
			}
		}
		return ownerMaps{byID: byID, byName: byName}, nil
	}, func(data ownerMaps) {
		if c.schemaOwners == nil {
			c.schemaOwners = map[string]ownerCacheEntry{}
		}
		c.schemaOwners[catalogName] = ownerCacheEntry{data: data, expiresAt: c.now().Add(ownerCacheTTL)}
	})
}

func (c *Client) schemaOwnerByID(ctx context.Context, catalogName, schemaID string) (string, error) {
	if catalogName == "" || schemaID == "" {
		return "", nil
	}
	data, err := c.loadSchemaOwners(ctx, catalogName)
	if err != nil {
		return "", err
	}
	return data.byID[schemaID], nil
}

func (c *Client) schemaOwnerByName(ctx context.Context, catalogName, schemaName string) (string, error) {
	if catalogName == "" || schemaName == "" {
		return "", nil
	}
	data, err := c.loadSchemaOwners(ctx, catalogName)
	if err != nil {
		return "", err
	}
	return data.byName[schemaName], nil
}

// tableOwnerByID reads the owners of all finalized tables in (catalogName, schemaName)
// in one list call as DataWell's own account and caches them for 5 seconds.
// Returns ("", false, nil) for an unfinalized staging table not present in the
// schema's tables list.
func (c *Client) tableOwnerByID(ctx context.Context, catalogName, schemaName, tableID string) (string, bool, error) {
	if catalogName == "" || schemaName == "" || tableID == "" {
		return "", false, nil
	}
	now := c.now()
	key := catalogName + "\x00" + schemaName
	c.ownerMu.Lock()
	if entry, ok := c.tableOwners[key]; ok && now.Before(entry.expiresAt) {
		owner, exists := entry.byID[tableID]
		c.ownerMu.Unlock()
		return owner, exists, nil
	}
	c.ownerMu.Unlock()

	data, err := c.runSingleflight(ctx, "tbl:"+key, func(fillCtx context.Context) (ownerMaps, error) {
		tables, err := c.listAllTablesAsDataWell(fillCtx, catalogName, schemaName)
		if err != nil {
			return ownerMaps{}, err
		}
		byID := make(map[string]string, len(tables))
		for _, t := range tables {
			if t.TableID != "" {
				byID[t.TableID] = strings.ToLower(t.Owner)
			}
		}
		return ownerMaps{byID: byID}, nil
	}, func(data ownerMaps) {
		if c.tableOwners == nil {
			c.tableOwners = map[string]tableOwnerEntry{}
		}
		c.tableOwners[key] = tableOwnerEntry{byID: data.byID, expiresAt: c.now().Add(ownerCacheTTL)}
	})
	if err != nil {
		return "", false, err
	}
	owner, exists := data.byID[tableID]
	return owner, exists, nil
}

func (c *Client) externalLocationOwnerByID(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	now := c.now()
	c.ownerMu.Lock()
	if now.Before(c.extLocOwners.expiresAt) {
		owner := c.extLocOwners.data.byID[id]
		c.ownerMu.Unlock()
		return owner, nil
	}
	c.ownerMu.Unlock()

	data, err := c.runSingleflight(ctx, "ext", func(fillCtx context.Context) (ownerMaps, error) {
		locs, err := c.listExternalLocationsAsDataWell(fillCtx)
		if err != nil {
			return ownerMaps{}, err
		}
		byID := make(map[string]string, len(locs))
		for _, l := range locs {
			if l.ID != "" {
				byID[l.ID] = strings.ToLower(l.Owner)
			}
		}
		return ownerMaps{byID: byID}, nil
	}, func(data ownerMaps) {
		c.extLocOwners = ownerCacheEntry{data: data, expiresAt: c.now().Add(ownerCacheTTL)}
	})
	if err != nil {
		return "", err
	}
	return data.byID[id], nil
}
