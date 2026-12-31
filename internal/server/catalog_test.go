package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/catalog"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/store/storetest"
)

// pretendUC models Unity Catalog v0.8.0's REST, SCIM, token-exchange, and OPA
// authorization callback behavior closely enough to exercise every C1 handler
// and policy rule end-to-end against PostgreSQL.
type pretendUC struct {
	mu          sync.Mutex
	metastoreID string
	policy      http.Handler
	override    func(http.ResponseWriter, *http.Request) bool
	users       map[string]*ucUser // lower(email) -> user
	catalogs    map[string]*ucCat  // name -> catalog
	schemas     map[string]*ucSch  // cat.sch -> schema
	tables      map[string]*ucTbl  // cat.sch.tbl -> table
	extLocs     []ucExtLoc
	seq         int
}

type ucUser struct {
	ID          string
	Email       string
	DisplayName string
	ExternalID  string
	Active      bool
}

type ucCat struct {
	ID              string
	Name            string
	Comment         string
	Properties      map[string]string
	Owner           string
	StorageRoot     string
	StorageLocation string
}

type ucSch struct {
	ID              string
	CatalogName     string
	Name            string
	Comment         string
	Properties      map[string]string
	Owner           string
	StorageRoot     string
	StorageLocation string
}

type ucTbl struct {
	ID               string
	CatalogName      string
	SchemaName       string
	Name             string
	TableType        string
	DataSourceFormat string
	StorageLocation  string
	Columns          []map[string]any
	Properties       map[string]string
	Owner            string
	CreatedBy        string
	UpdatedBy        string
}

type ucExtLoc struct {
	ID    string
	Name  string
	URL   string
	Owner string
}

func newPretendUC() *pretendUC {
	return &pretendUC{
		metastoreID: "00000000-0000-0000-0000-000000000001",
		users: map[string]*ucUser{
			"admin": {ID: "u-admin", Email: "admin", DisplayName: "Admin", Active: true},
			catalog.DataWellEmail: {
				ID: "u-dw", Email: catalog.DataWellEmail, DisplayName: "DataWell",
				ExternalID: catalog.DataWellExternalID, Active: true,
			},
		},
		catalogs: map[string]*ucCat{
			"main": {
				ID: "cat-main", Name: "main", Owner: "admin",
				StorageRoot:     "s3://datawell/main",
				StorageLocation: "s3://datawell/main/__unitystorage/catalogs/cat-main",
			},
		},
		schemas: map[string]*ucSch{},
		tables:  map[string]*ucTbl{},
		extLocs: []ucExtLoc{{ID: "ext-1", Name: "storage", URL: "s3://datawell", Owner: "admin"}},
	}
}

func (p *pretendUC) nextID(prefix string) string {
	p.seq++
	return fmt.Sprintf("%s-%d", prefix, p.seq)
}

func (p *pretendUC) askOPA(u *ucUser, priv string, res map[string]any) bool {
	if p.policy == nil {
		return true
	}
	payload, _ := json.Marshal(map[string]any{
		"input": map[string]any{
			"principal": map[string]any{"id": u.ID, "email": u.Email, "external_id": u.ExternalID},
			"privilege": priv,
			"resource":  res,
		},
	})
	rec := httptest.NewRecorder()
	p.policy.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/data/uc/authz", bytes.NewReader(payload)))
	var ans struct {
		Result struct {
			Allow bool `json:"allow"`
		} `json:"result"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ans)
	return rec.Code == 200 && ans.Result.Allow
}

func (p *pretendUC) authUser(r *http.Request) *ucUser {
	hdr := r.Header.Get("Authorization")
	if !strings.HasPrefix(hdr, "Bearer ") {
		return nil
	}
	tok := strings.TrimPrefix(hdr, "Bearer ")
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[strings.ToLower(claims.Sub)]
	if u == nil || !u.Active {
		return nil
	}
	cp := *u
	return &cp
}

func (p *pretendUC) canReadCatalog(u *ucUser, c *ucCat) bool {
	ms := map[string]any{"id": p.metastoreID, "type": "METASTORE", "parents": []any{}}
	res := map[string]any{"id": c.ID, "type": "CATALOG", "name": c.Name, "parents": []any{}}
	return p.askOPA(u, "OWNER", ms) || p.askOPA(u, "READ_METADATA", ms) ||
		p.askOPA(u, "OWNER", res) || p.askOPA(u, "MANAGE", res) ||
		p.askOPA(u, "USE_CATALOG", res) || p.askOPA(u, "READ_METADATA", res)
}

func (p *pretendUC) canReadSchema(u *ucUser, c *ucCat, s *ucSch) bool {
	ms := map[string]any{"id": p.metastoreID, "type": "METASTORE", "parents": []any{}}
	catRes := map[string]any{"id": c.ID, "type": "CATALOG", "name": c.Name, "parents": []any{}}
	schRes := map[string]any{"id": s.ID, "type": "SCHEMA", "name": s.Name, "parents": []any{catRes}}
	return p.askOPA(u, "OWNER", ms) || p.askOPA(u, "READ_METADATA", ms) ||
		p.askOPA(u, "OWNER", catRes) || p.askOPA(u, "MANAGE", catRes) || p.askOPA(u, "READ_METADATA", catRes) ||
		(p.askOPA(u, "USE_CATALOG", catRes) && (p.askOPA(u, "OWNER", schRes) || p.askOPA(u, "MANAGE", schRes) || p.askOPA(u, "USE_SCHEMA", schRes) || p.askOPA(u, "READ_METADATA", schRes)))
}

func (p *pretendUC) canReadTable(u *ucUser, c *ucCat, s *ucSch, t *ucTbl) bool {
	ms := map[string]any{"id": p.metastoreID, "type": "METASTORE", "parents": []any{}}
	catRes := map[string]any{"id": c.ID, "type": "CATALOG", "name": c.Name, "parents": []any{}}
	schRes := map[string]any{"id": s.ID, "type": "SCHEMA", "name": s.Name, "parents": []any{catRes}}
	tblRes := map[string]any{"id": t.ID, "type": "TABLE", "name": t.Name, "parents": []any{schRes, catRes}}
	return p.askOPA(u, "OWNER", ms) || p.askOPA(u, "READ_METADATA", ms) ||
		p.askOPA(u, "OWNER", catRes) || p.askOPA(u, "MANAGE", catRes) || p.askOPA(u, "READ_METADATA", catRes) ||
		(p.askOPA(u, "USE_CATALOG", catRes) && (p.askOPA(u, "OWNER", schRes) || p.askOPA(u, "MANAGE", schRes) || p.askOPA(u, "READ_METADATA", schRes))) ||
		(p.askOPA(u, "USE_CATALOG", catRes) && p.askOPA(u, "USE_SCHEMA", schRes) &&
			(p.askOPA(u, "OWNER", tblRes) || p.askOPA(u, "MANAGE", tblRes) || p.askOPA(u, "SELECT", tblRes) || p.askOPA(u, "READ_METADATA", tblRes)))
}

func ucErr(w http.ResponseWriter, status int, code, msg string) {
	httpapi.JSON(w, status, map[string]string{"error_code": code, "message": msg})
}

func (p *pretendUC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	ov := p.override
	p.mu.Unlock()
	if ov != nil && ov(w, r) {
		return
	}
	const uc = "/api/2.1/unity-catalog"
	const scim = "/api/1.0/unity-control/scim2/Users"
	if r.Method == http.MethodPost && r.URL.Path == "/api/1.0/unity-control/auth/tokens" {
		_ = r.ParseForm()
		parts := strings.Split(r.Form.Get("subject_token"), ".")
		if len(parts) != 3 {
			ucErr(w, 400, "INVALID_ARGUMENT", "bad jwt")
			return
		}
		raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var claims struct {
			Email string `json:"email"`
		}
		_ = json.Unmarshal(raw, &claims)
		p.mu.Lock()
		u := p.users[strings.ToLower(claims.Email)]
		p.mu.Unlock()
		if u == nil || !u.Active || u.Email == "admin" {
			ucErr(w, 400, "INVALID_ARGUMENT", "User not allowed")
			return
		}
		payload, _ := json.Marshal(map[string]any{"sub": u.Email, "exp": time.Now().Add(time.Hour).Unix()})
		httpapi.JSON(w, 200, map[string]string{
			"access_token": "hdr." + base64.RawURLEncoding.EncodeToString(payload) + ".sig",
		})
		return
	}

	u := p.authUser(r)
	if u == nil {
		ucErr(w, 401, "UNAUTHENTICATED", "No authorization found")
		return
	}

	ms := map[string]any{"id": p.metastoreID, "type": "METASTORE", "parents": []any{}}

	switch {
	case r.URL.Path == scim && r.Method == http.MethodGet:
		if !p.askOPA(u, "OWNER", ms) {
			ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
			return
		}
		filter := strings.ToLower(r.URL.Query().Get("filter"))
		p.mu.Lock()
		var list []map[string]any
		for _, usr := range p.users {
			if filter == "" || strings.Contains(filter, `"`+strings.ToLower(usr.Email)+`"`) {
				list = append(list, map[string]any{
					"id": usr.ID, "userName": usr.Email, "displayName": usr.DisplayName,
					"externalId": usr.ExternalID, "active": usr.Active,
					"emails": []map[string]any{{"value": usr.Email, "primary": true}},
				})
			}
		}
		p.mu.Unlock()
		httpapi.JSON(w, 200, map[string]any{"Resources": list})

	case r.URL.Path == scim && r.Method == http.MethodPost:
		if !p.askOPA(u, "OWNER", ms) {
			ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
			return
		}
		var in struct {
			DisplayName string `json:"displayName"`
			ExternalID  string `json:"externalId"`
			Emails      []struct {
				Value string `json:"value"`
			} `json:"emails"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		em := strings.ToLower(in.Emails[0].Value)
		p.mu.Lock()
		if _, exists := p.users[em]; exists {
			p.mu.Unlock()
			ucErr(w, 409, "ALREADY_EXISTS", "exists")
			return
		}
		nu := &ucUser{ID: p.nextID("u"), Email: em, DisplayName: in.DisplayName, ExternalID: in.ExternalID, Active: true}
		p.users[em] = nu
		p.mu.Unlock()
		httpapi.JSON(w, 201, map[string]any{"id": nu.ID, "userName": nu.Email, "externalId": nu.ExternalID, "active": true})

	case strings.HasPrefix(r.URL.Path, scim+"/") && r.Method == http.MethodPut:
		if !p.askOPA(u, "OWNER", ms) {
			ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
			return
		}
		id, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, scim+"/"))
		var in struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
			ExternalID  string `json:"externalId"`
			Active      *bool  `json:"active"`
			Emails      []struct {
				Value string `json:"value"`
			} `json:"emails"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.ID != id {
			ucErr(w, 409, "ALREADY_EXISTS", "User id mismatch")
			return
		}
		p.mu.Lock()
		var target *ucUser
		for _, usr := range p.users {
			if usr.ID == id {
				target = usr
				break
			}
		}
		if target == nil {
			p.mu.Unlock()
			ucErr(w, 404, "NOT_FOUND", "not found")
			return
		}
		if in.DisplayName != "" {
			target.DisplayName = in.DisplayName
		}
		if in.ExternalID != "" {
			target.ExternalID = in.ExternalID
		}
		if in.Active != nil {
			target.Active = *in.Active
		}
		resp := map[string]any{"id": target.ID, "userName": target.Email, "displayName": target.DisplayName, "externalId": target.ExternalID, "active": target.Active}
		p.mu.Unlock()
		httpapi.JSON(w, 200, resp)

	case r.URL.Path == uc+"/metastore_summary" && r.Method == http.MethodGet:
		httpapi.JSON(w, 200, map[string]any{"metastore_id": p.metastoreID})

	case r.URL.Path == uc+"/external-locations" && r.Method == http.MethodGet:
		p.mu.Lock()
		locs := make([]map[string]any, 0, len(p.extLocs))
		for _, l := range p.extLocs {
			locs = append(locs, map[string]any{"id": l.ID, "name": l.Name, "url": l.URL, "owner": l.Owner})
		}
		p.mu.Unlock()
		httpapi.JSON(w, 200, map[string]any{"external_locations": locs})

	case r.URL.Path == uc+"/catalogs" && r.Method == http.MethodGet:
		p.mu.Lock()
		cats := make([]*ucCat, 0, len(p.catalogs))
		for _, c := range p.catalogs {
			cats = append(cats, c)
		}
		p.mu.Unlock()
		slices.SortFunc(cats, func(a, b *ucCat) int { return strings.Compare(a.Name, b.Name) })
		out := []map[string]any{}
		for _, c := range cats {
			if p.canReadCatalog(u, c) {
				out = append(out, p.catJSON(c))
			}
		}
		httpapi.JSON(w, 200, map[string]any{"catalogs": out})

	case r.URL.Path == uc+"/catalogs" && r.Method == http.MethodPost:
		if !p.askOPA(u, "OWNER", ms) && !p.askOPA(u, "CREATE_CATALOG", ms) {
			ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
			return
		}
		var in struct {
			Name        string            `json:"name"`
			Comment     string            `json:"comment"`
			Properties  map[string]string `json:"properties"`
			StorageRoot string            `json:"storage_root"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		p.mu.Lock()
		if _, exists := p.catalogs[in.Name]; exists {
			p.mu.Unlock()
			ucErr(w, 409, "CATALOG_ALREADY_EXISTS", "exists")
			return
		}
		c := &ucCat{ID: p.nextID("cat"), Name: in.Name, Comment: in.Comment, Properties: in.Properties, Owner: u.Email, StorageRoot: in.StorageRoot}
		if c.StorageRoot != "" {
			c.StorageLocation = strings.TrimRight(c.StorageRoot, "/") + "/__unitystorage/catalogs/" + c.ID
		}
		p.catalogs[in.Name] = c
		p.mu.Unlock()
		httpapi.JSON(w, 200, p.catJSON(c))

	case strings.HasPrefix(r.URL.Path, uc+"/catalogs/"):
		name, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, uc+"/catalogs/"))
		p.mu.Lock()
		c := p.catalogs[name]
		p.mu.Unlock()
		if c == nil {
			ucErr(w, 404, "CATALOG_NOT_FOUND", "not found")
			return
		}
		catRes := map[string]any{"id": c.ID, "type": "CATALOG", "name": c.Name, "parents": []any{}}
		switch r.Method {
		case http.MethodGet:
			if !p.canReadCatalog(u, c) {
				ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
				return
			}
			httpapi.JSON(w, 200, p.catJSON(c))
		case http.MethodPatch:
			if !p.askOPA(u, "OWNER", ms) && !p.askOPA(u, "OWNER", catRes) && !p.askOPA(u, "MANAGE", catRes) {
				ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
				return
			}
			var in struct {
				Comment    *string            `json:"comment"`
				Properties *map[string]string `json:"properties"`
				NewName    *string            `json:"new_name"`
				Owner      *string            `json:"owner"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			p.mu.Lock()
			if in.Comment != nil {
				c.Comment = *in.Comment
			}
			if in.Properties != nil {
				c.Properties = *in.Properties
			}
			if in.Owner != nil {
				c.Owner = *in.Owner
			}
			if in.NewName != nil && *in.NewName != "" && *in.NewName != c.Name {
				delete(p.catalogs, c.Name)
				c.Name = *in.NewName
				p.catalogs[c.Name] = c
			}
			p.mu.Unlock()
			httpapi.JSON(w, 200, p.catJSON(c))
		case http.MethodDelete:
			if !p.askOPA(u, "OWNER", ms) && !p.askOPA(u, "OWNER", catRes) && !p.askOPA(u, "MANAGE", catRes) {
				ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
				return
			}
			p.mu.Lock()
			delete(p.catalogs, name)
			p.mu.Unlock()
			httpapi.JSON(w, 200, map[string]any{})
		}

	case r.URL.Path == uc+"/schemas" && r.Method == http.MethodGet:
		catName := r.URL.Query().Get("catalog_name")
		p.mu.Lock()
		c := p.catalogs[catName]
		var schs []*ucSch
		for _, s := range p.schemas {
			if s.CatalogName == catName {
				schs = append(schs, s)
			}
		}
		p.mu.Unlock()
		if c == nil {
			ucErr(w, 404, "CATALOG_NOT_FOUND", "not found")
			return
		}
		// Return schemas in reverse order so tests verify DataWell's own schema sorting.
		slices.SortFunc(schs, func(a, b *ucSch) int { return strings.Compare(b.Name, a.Name) })
		out := []map[string]any{}
		for _, s := range schs {
			if p.canReadSchema(u, c, s) {
				out = append(out, p.schJSON(s))
			}
		}
		httpapi.JSON(w, 200, map[string]any{"schemas": out})

	case r.URL.Path == uc+"/schemas" && r.Method == http.MethodPost:
		var in struct {
			CatalogName string            `json:"catalog_name"`
			Name        string            `json:"name"`
			Comment     string            `json:"comment"`
			Properties  map[string]string `json:"properties"`
			StorageRoot string            `json:"storage_root"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		p.mu.Lock()
		c := p.catalogs[in.CatalogName]
		p.mu.Unlock()
		if c == nil {
			ucErr(w, 404, "CATALOG_NOT_FOUND", "not found")
			return
		}
		catRes := map[string]any{"id": c.ID, "type": "CATALOG", "name": c.Name, "parents": []any{}}
		if !p.askOPA(u, "OWNER", catRes) && !(p.askOPA(u, "USE_CATALOG", catRes) && p.askOPA(u, "CREATE_SCHEMA", catRes)) {
			ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
			return
		}
		key := in.CatalogName + "." + in.Name
		p.mu.Lock()
		if _, exists := p.schemas[key]; exists {
			p.mu.Unlock()
			ucErr(w, 409, "SCHEMA_ALREADY_EXISTS", "exists")
			return
		}
		s := &ucSch{ID: p.nextID("sch"), CatalogName: in.CatalogName, Name: in.Name, Comment: in.Comment, Properties: in.Properties, Owner: u.Email, StorageRoot: in.StorageRoot}
		p.schemas[key] = s
		p.mu.Unlock()
		httpapi.JSON(w, 200, p.schJSON(s))

	case strings.HasPrefix(r.URL.Path, uc+"/schemas/"):
		full, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, uc+"/schemas/"))
		p.mu.Lock()
		s := p.schemas[full]
		var c *ucCat
		if s != nil {
			c = p.catalogs[s.CatalogName]
		}
		p.mu.Unlock()
		if s == nil || c == nil {
			ucErr(w, 404, "SCHEMA_NOT_FOUND", "not found")
			return
		}
		catRes := map[string]any{"id": c.ID, "type": "CATALOG", "name": c.Name, "parents": []any{}}
		schRes := map[string]any{"id": s.ID, "type": "SCHEMA", "name": s.Name, "parents": []any{catRes}}
		switch r.Method {
		case http.MethodGet:
			if !p.canReadSchema(u, c, s) {
				ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
				return
			}
			httpapi.JSON(w, 200, p.schJSON(s))
		case http.MethodPatch:
			if !p.askOPA(u, "OWNER", ms) && !p.askOPA(u, "OWNER", catRes) && !p.askOPA(u, "MANAGE", catRes) &&
				!(p.askOPA(u, "USE_CATALOG", catRes) && (p.askOPA(u, "OWNER", schRes) || p.askOPA(u, "MANAGE", schRes))) {
				ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
				return
			}
			var in struct {
				Comment    *string            `json:"comment"`
				Properties *map[string]string `json:"properties"`
				NewName    *string            `json:"new_name"`
				Owner      *string            `json:"owner"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			p.mu.Lock()
			if in.Comment != nil {
				s.Comment = *in.Comment
			}
			if in.Properties != nil {
				s.Properties = *in.Properties
			}
			if in.Owner != nil {
				s.Owner = *in.Owner
			}
			if in.NewName != nil && *in.NewName != "" && *in.NewName != s.Name {
				delete(p.schemas, full)
				s.Name = *in.NewName
				p.schemas[s.CatalogName+"."+s.Name] = s
			}
			p.mu.Unlock()
			httpapi.JSON(w, 200, p.schJSON(s))
		case http.MethodDelete:
			if !p.askOPA(u, "OWNER", catRes) && !p.askOPA(u, "MANAGE", catRes) &&
				!(p.askOPA(u, "USE_CATALOG", catRes) && (p.askOPA(u, "OWNER", schRes) || p.askOPA(u, "MANAGE", schRes))) {
				ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
				return
			}
			p.mu.Lock()
			delete(p.schemas, full)
			p.mu.Unlock()
			httpapi.JSON(w, 200, map[string]any{})
		}

	case r.URL.Path == uc+"/tables" && r.Method == http.MethodGet:
		catName := r.URL.Query().Get("catalog_name")
		schName := r.URL.Query().Get("schema_name")
		p.mu.Lock()
		c := p.catalogs[catName]
		s := p.schemas[catName+"."+schName]
		var tbls []*ucTbl
		for _, t := range p.tables {
			if t.CatalogName == catName && t.SchemaName == schName {
				tbls = append(tbls, t)
			}
		}
		p.mu.Unlock()
		if c == nil {
			ucErr(w, 404, "CATALOG_NOT_FOUND", "not found")
			return
		}
		if s == nil {
			ucErr(w, 404, "SCHEMA_NOT_FOUND", "not found")
			return
		}
		slices.SortFunc(tbls, func(a, b *ucTbl) int { return strings.Compare(a.Name, b.Name) })
		visible := []map[string]any{}
		for _, t := range tbls {
			if p.canReadTable(u, c, s, t) {
				visible = append(visible, p.tblJSON(t))
			}
		}
		start := 0
		if pt := r.URL.Query().Get("page_token"); pt != "" {
			if idx, err := strconv.Atoi(pt); err == nil && idx >= 0 && idx <= len(visible) {
				start = idx
			}
		}
		limit := len(visible)
		if mr := r.URL.Query().Get("max_results"); mr != "" {
			if n, err := strconv.Atoi(mr); err == nil && n > 0 && n < limit {
				limit = n
			}
		}
		end := start + limit
		if end > len(visible) {
			end = len(visible)
		}
		resp := map[string]any{"tables": visible[start:end]}
		if end < len(visible) {
			resp["next_page_token"] = strconv.Itoa(end)
		}
		httpapi.JSON(w, 200, resp)

	case r.URL.Path == uc+"/tables" && r.Method == http.MethodPost:
		var in struct {
			CatalogName      string            `json:"catalog_name"`
			SchemaName       string            `json:"schema_name"`
			Name             string            `json:"name"`
			TableType        string            `json:"table_type"`
			DataSourceFormat string            `json:"data_source_format"`
			StorageLocation  string            `json:"storage_location"`
			Columns          []map[string]any  `json:"columns"`
			Properties       map[string]string `json:"properties"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Columns == nil {
			ucErr(w, 400, "INVALID_ARGUMENT", "columns required in UC 0.8.0")
			return
		}
		p.mu.Lock()
		c := p.catalogs[in.CatalogName]
		s := p.schemas[in.CatalogName+"."+in.SchemaName]
		p.mu.Unlock()
		if c == nil {
			ucErr(w, 404, "CATALOG_NOT_FOUND", "not found")
			return
		}
		if s == nil {
			ucErr(w, 404, "SCHEMA_NOT_FOUND", "not found")
			return
		}
		catRes := map[string]any{"id": c.ID, "type": "CATALOG", "name": c.Name, "parents": []any{}}
		schRes := map[string]any{"id": s.ID, "type": "SCHEMA", "name": s.Name, "parents": []any{catRes}}
		if !(p.askOPA(u, "OWNER", catRes) || p.askOPA(u, "USE_CATALOG", catRes)) ||
			!(p.askOPA(u, "OWNER", schRes) || (p.askOPA(u, "USE_SCHEMA", schRes) && p.askOPA(u, "CREATE_TABLE", schRes))) {
			ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
			return
		}
		key := in.CatalogName + "." + in.SchemaName + "." + in.Name
		p.mu.Lock()
		if _, exists := p.tables[key]; exists {
			p.mu.Unlock()
			ucErr(w, 409, "TABLE_ALREADY_EXISTS", "exists")
			return
		}
		t := &ucTbl{
			ID: p.nextID("tbl"), CatalogName: in.CatalogName, SchemaName: in.SchemaName, Name: in.Name,
			TableType: in.TableType, DataSourceFormat: in.DataSourceFormat, StorageLocation: in.StorageLocation,
			Columns: in.Columns, Properties: in.Properties, Owner: u.Email, CreatedBy: u.Email, UpdatedBy: u.Email,
		}
		p.tables[key] = t
		p.mu.Unlock()
		httpapi.JSON(w, 200, p.tblJSON(t))

	case strings.HasPrefix(r.URL.Path, uc+"/tables/"):
		full, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, uc+"/tables/"))
		p.mu.Lock()
		t := p.tables[full]
		var c *ucCat
		var s *ucSch
		if t != nil {
			c = p.catalogs[t.CatalogName]
			s = p.schemas[t.CatalogName+"."+t.SchemaName]
		}
		p.mu.Unlock()
		if t == nil || c == nil || s == nil {
			ucErr(w, 404, "TABLE_NOT_FOUND", "not found")
			return
		}
		catRes := map[string]any{"id": c.ID, "type": "CATALOG", "name": c.Name, "parents": []any{}}
		schRes := map[string]any{"id": s.ID, "type": "SCHEMA", "name": s.Name, "parents": []any{catRes}}
		tblRes := map[string]any{"id": t.ID, "type": "TABLE", "name": t.Name, "parents": []any{schRes, catRes}}
		switch r.Method {
		case http.MethodGet:
			if !p.canReadTable(u, c, s, t) {
				ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
				return
			}
			httpapi.JSON(w, 200, p.tblJSON(t))
		case http.MethodPatch:
			if !p.askOPA(u, "OWNER", ms) && !p.askOPA(u, "OWNER", catRes) && !p.askOPA(u, "MANAGE", catRes) &&
				!(p.askOPA(u, "USE_CATALOG", catRes) && (p.askOPA(u, "OWNER", schRes) || p.askOPA(u, "MANAGE", schRes))) &&
				!(p.askOPA(u, "USE_CATALOG", catRes) && p.askOPA(u, "USE_SCHEMA", schRes) && (p.askOPA(u, "OWNER", tblRes) || p.askOPA(u, "MANAGE", tblRes))) {
				ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
				return
			}
			var in struct {
				Owner string `json:"owner"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			p.mu.Lock()
			t.Owner = in.Owner
			t.UpdatedBy = u.Email
			p.mu.Unlock()
			httpapi.JSON(w, 200, p.tblJSON(t))
		case http.MethodDelete:
			if !p.askOPA(u, "OWNER", catRes) && !p.askOPA(u, "MANAGE", catRes) &&
				!(p.askOPA(u, "USE_CATALOG", catRes) && (p.askOPA(u, "OWNER", schRes) || p.askOPA(u, "MANAGE", schRes))) &&
				!(p.askOPA(u, "USE_CATALOG", catRes) && p.askOPA(u, "USE_SCHEMA", schRes) && (p.askOPA(u, "OWNER", tblRes) || p.askOPA(u, "MANAGE", tblRes))) {
				ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
				return
			}
			p.mu.Lock()
			delete(p.tables, full)
			p.mu.Unlock()
			httpapi.JSON(w, 200, map[string]any{})
		}

	case r.URL.Path == uc+"/temporary-table-credentials" && r.Method == http.MethodPost:
		var in struct {
			TableID   string `json:"table_id"`
			Operation string `json:"operation"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		p.mu.Lock()
		var t *ucTbl
		for _, cand := range p.tables {
			if cand.ID == in.TableID {
				t = cand
				break
			}
		}
		var c *ucCat
		var s *ucSch
		if t != nil {
			c = p.catalogs[t.CatalogName]
			s = p.schemas[t.CatalogName+"."+t.SchemaName]
		}
		p.mu.Unlock()
		if t == nil || c == nil || s == nil {
			ucErr(w, 404, "TABLE_NOT_FOUND", "not found")
			return
		}
		catRes := map[string]any{"id": c.ID, "type": "CATALOG", "name": c.Name, "parents": []any{}}
		schRes := map[string]any{"id": s.ID, "type": "SCHEMA", "name": s.Name, "parents": []any{catRes}}
		tblRes := map[string]any{"id": t.ID, "type": "TABLE", "name": t.Name, "parents": []any{schRes, catRes}}
		okCat := p.askOPA(u, "OWNER", catRes) || p.askOPA(u, "USE_CATALOG", catRes)
		okSch := p.askOPA(u, "OWNER", schRes) || p.askOPA(u, "USE_SCHEMA", schRes)
		var okTbl bool
		if in.Operation == "READ" {
			okTbl = p.askOPA(u, "OWNER", tblRes) || p.askOPA(u, "SELECT", tblRes)
		} else {
			okTbl = p.askOPA(u, "OWNER", tblRes) || (p.askOPA(u, "SELECT", tblRes) && p.askOPA(u, "MODIFY", tblRes))
		}
		if !okCat || !okSch || !okTbl {
			ucErr(w, 403, "PERMISSION_DENIED", "Access denied.")
			return
		}
		httpapi.JSON(w, 200, map[string]any{
			"aws_temp_credentials": map[string]any{
				"access_key_id":     "AKIAEXAMPLE",
				"secret_access_key": "secret",
				"session_token":     "session",
			},
			"expiration_time": time.Now().Add(time.Hour).UnixMilli(),
			"url":             t.StorageLocation,
		})

	default:
		ucErr(w, 404, "NOT_FOUND", "unknown path "+r.URL.Path)
	}
}

func (p *pretendUC) catJSON(c *ucCat) map[string]any {
	m := map[string]any{
		"id":   c.ID, // UC 0.8.0 extra field; DataWell must strip it to match compatible.CatalogCatalogInfo
		"name": c.Name, "full_name": c.Name, "owner": c.Owner,
	}
	if c.Comment != "" {
		m["comment"] = c.Comment
	}
	if c.Properties != nil {
		m["properties"] = c.Properties
	}
	if c.StorageRoot != "" {
		m["storage_root"] = c.StorageRoot
	}
	if c.StorageLocation != "" {
		m["storage_location"] = c.StorageLocation
	}
	return m
}

func (p *pretendUC) schJSON(s *ucSch) map[string]any {
	m := map[string]any{
		"schema_id": s.ID, "catalog_name": s.CatalogName, "name": s.Name,
		"full_name": s.CatalogName + "." + s.Name, "owner": s.Owner,
	}
	if s.Comment != "" {
		m["comment"] = s.Comment
	}
	if s.Properties != nil {
		m["properties"] = s.Properties
	}
	if s.StorageRoot != "" {
		m["storage_root"] = s.StorageRoot
	}
	if s.StorageLocation != "" {
		m["storage_location"] = s.StorageLocation
	}
	return m
}

func (p *pretendUC) tblJSON(t *ucTbl) map[string]any {
	m := map[string]any{
		"table_id": t.ID, "catalog_name": t.CatalogName, "schema_name": t.SchemaName,
		"name": t.Name, "full_name": t.CatalogName + "." + t.SchemaName + "." + t.Name,
		"table_type": t.TableType, "data_source_format": t.DataSourceFormat,
		"storage_location": t.StorageLocation, "columns": t.Columns,
		"owner": t.Owner, "created_by": t.CreatedBy, "updated_by": t.UpdatedBy,
	}
	if t.Properties != nil {
		m["properties"] = t.Properties
	}
	return m
}

func newCatalogSite(t *testing.T) (s *site, uc *pretendUC, catClient *catalog.Client, ada, mei, noam, robot *client, robotID string) {
	t.Helper()
	db := storetest.New(t)
	uc = newPretendUC()
	ucSrv := httptest.NewServer(uc)
	t.Cleanup(ucSrv.Close)

	k, err := catalog.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ks, err := catalog.NewKeySet(k)
	if err != nil {
		t.Fatal(err)
	}
	catClient = catalog.NewClient(ucSrv.URL, "http://datawell:8080", catalog.DefaultAudience, ks, db)
	uc.policy = catClient.PolicyHandler()

	handler, err := New(Config{App: fstest.MapFS{}, DB: db, Catalog: catClient})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	s = &site{t: t, url: srv.URL, db: db}
	s.ada = s.addUser("ada@example.com", "Ada Bello", true)
	s.mei = s.addUser("mei@example.com", "Mei Tanaka", false)
	s.addUser("noam@example.com", "Noam Levy", false)
	ada, mei, noam = s.signIn("ada@example.com"), s.signIn("mei@example.com"), s.signIn("noam@example.com")
	robot, robotID, _ = s.robot(ada)
	return s, uc, catClient, ada, mei, noam, robot, robotID
}

const ucAPI = "/api/2.1/unity-catalog"

func TestCatalogEndToEndAllRolesAndOperations(t *testing.T) {
	t.Parallel()
	s, uc, _, ada, mei, noam, robot, robotID := newCatalogSite(t)
	stranger := s.anonymous()

	// Discovery endpoints published before /.well-known/ 404 fallback.
	disc := stranger.want(200, "GET", "/.well-known/openid-configuration", "")
	if disc.at("issuer") != "http://datawell:8080" || disc.at("jwks_uri") != "http://datawell:8080/.well-known/jwks.json" {
		t.Fatalf("discovery = %v", disc.body)
	}
	jwks := stranger.want(200, "GET", "/.well-known/jwks.json", "")
	if len(jwks.at("keys").([]any)) != 1 {
		t.Fatalf("jwks = %v", jwks.body)
	}

	// Metastores: Summary & Current.
	strict[compatible.CatalogGetMetastoreSummaryResponse](ada.want(200, "GET", ucAPI+"/metastore_summary", ""))
	strict[compatible.CatalogGetMetastoreSummaryResponse](mei.want(200, "GET", ucAPI+"/metastore_summary", ""))
	strict[compatible.CatalogGetMetastoreSummaryResponse](robot.want(200, "GET", ucAPI+"/metastore_summary", ""))
	cur := mei.want(200, "GET", ucAPI+"/current-metastore-assignment", "")
	strict[compatible.CatalogMetastoreAssignment](cur)
	if cur.at("metastore_id") != uc.metastoreID || cur.at("workspace_id") != 1.0 || cur.at("default_catalog_name") != "main" {
		t.Fatalf("current-metastore-assignment = %v", cur.body)
	}

	// Catalogs: everyone sees main; only admin creates private catalog.
	meiCats := mei.want(200, "GET", ucAPI+"/catalogs", "")
	strict[compatible.CatalogListCatalogsResponse](meiCats)
	if meiCats.texts(meiCats.at("catalogs"), "name") != "main" {
		t.Fatalf("mei catalogs = %v", meiCats.body)
	}
	mei.want(403, "POST", ucAPI+"/catalogs", `{"name":"private"}`)
	robot.want(403, "POST", ucAPI+"/catalogs", `{"name":"private"}`)
	// Unsupported behavior-changing field refused by name.
	if msg := ada.want(400, "POST", ucAPI+"/catalogs", `{"name":"bad","connection_name":"pg"}`).at("message").(string); !strings.Contains(msg, "connection_name") {
		t.Fatalf("expected connection_name refusal, got %q", msg)
	}
	fin := ada.want(200, "POST", ucAPI+"/catalogs", `{"name":"finance","comment":"Finance data"}`)
	strict[compatible.CatalogCatalogInfo](fin)
	strict[compatible.CatalogCatalogInfo](ada.want(200, "GET", ucAPI+"/catalogs/finance", ""))
	// Invisible catalog -> 404 on GET, PATCH, DELETE, and schemas.List!
	mei.want(404, "GET", ucAPI+"/catalogs/finance", "")
	mei.want(404, "PATCH", ucAPI+"/catalogs/finance", `{"comment":"hack"}`)
	mei.want(404, "DELETE", ucAPI+"/catalogs/finance", "")
	mei.want(404, "GET", ucAPI+"/schemas?catalog_name=finance", "")
	mei.want(404, "POST", ucAPI+"/schemas", `{"catalog_name":"finance","name":"s1"}`)
	robot.want(404, "GET", ucAPI+"/catalogs/finance", "")

	// Update catalog comment and verify strict contract.
	strict[compatible.CatalogCatalogInfo](ada.want(200, "PATCH", ucAPI+"/catalogs/finance", `{"comment":"Updated"}`))
	// Mei can see main (USE_CATALOG) so PATCH/DELETE on main give 403 (visible but not permitted), NOT 404.
	mei.want(403, "PATCH", ucAPI+"/catalogs/main", `{"comment":"nope"}`)
	mei.want(403, "DELETE", ucAPI+"/catalogs/main", "")

	// Schemas: admin creates main.sales; Mei gets USE_CATALOG on main so POST /schemas gives 403.
	mei.want(403, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"sales"}`)
	sales := ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"sales","comment":"Sales"}`)
	strict[compatible.CatalogSchemaInfo](sales)
	salesID := sales.at("schema_id").(string)
	// Invisible schema -> 404 on GET/PATCH/DELETE/tables.List.
	mei.want(404, "GET", ucAPI+"/schemas/main.sales", "")
	mei.want(404, "PATCH", ucAPI+"/schemas/main.sales", `{"comment":"nope"}`)
	mei.want(404, "DELETE", ucAPI+"/schemas/main.sales", "")
	mei.want(404, "GET", ucAPI+"/tables?catalog_name=main&schema_name=sales", "")
	// Visible to admin.
	strict[compatible.CatalogListSchemasResponse](ada.want(200, "GET", ucAPI+"/schemas?catalog_name=main", ""))
	strict[compatible.CatalogSchemaInfo](ada.want(200, "PATCH", ucAPI+"/schemas/main.sales", `{"comment":"Sales v2"}`))

	// Tables: create validation (comment refused, MANAGED refused, file:// refused, non-admin refused, Delta empty columns allowed).
	if msg := ada.want(400, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"t1","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/t1","comment":"no"}`).at("message").(string); !strings.Contains(msg, "comment") {
		t.Fatalf("expected comment refusal, got %q", msg)
	}
	if msg := ada.want(400, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"t1","table_type":"MANAGED","data_source_format":"DELTA","storage_location":"s3://datawell/ext/t1"}`).at("message").(string); !strings.Contains(msg, "MANAGED") {
		t.Fatalf("expected MANAGED refusal, got %q", msg)
	}
	ada.want(400, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"bad","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"file:///secrets"}`)
	ada.want(400, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"bad","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://other-bucket/x"}`)
	mei.want(403, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"t1","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/t1"}`)

	// Admin creates EXTERNAL Delta table with omitted columns (sent as [] to UC).
	orders := ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"orders","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/orders"}`)
	strict[compatible.CatalogTableInfo](orders)
	ordersID := orders.at("table_id").(string)
	// Overlapping storage_location (same, child, parent, or inside main's __unitystorage) refused!
	for _, overlap := range []string{
		"s3://datawell/ext/orders",
		"s3://datawell/ext/orders/sub",
		"s3://datawell/ext",
		"s3://datawell/main/__unitystorage/catalogs/cat-main/tables/x",
	} {
		ada.want(400, "POST", ucAPI+"/tables", fmt.Sprintf(`{"catalog_name":"main","schema_name":"sales","name":"dup","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":%q}`, overlap))
	}
	salaries := ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"salaries","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/salaries"}`)
	salariesID := salaries.at("table_id").(string)

	// Hidden table: 404 on GET/PATCH/DELETE/temp-creds, table_exists:false on Exists!
	mei.want(404, "GET", ucAPI+"/tables/main.sales.orders", "")
	mei.want(404, "PATCH", ucAPI+"/tables/main.sales.orders", `{"owner":"mei@example.com"}`)
	mei.want(404, "DELETE", ucAPI+"/tables/main.sales.orders", "")
	mei.want(404, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", fmt.Sprintf(`{"table_id":%q,"operation":"READ"}`, ordersID))
	ex := mei.want(200, "GET", ucAPI+"/tables/main.sales.orders/exists", "")
	strict[compatible.CatalogTableExistsResponse](ex)
	if ex.at("table_exists") != false {
		t.Fatalf("hidden table_exists = %v, want false", ex.body)
	}

	// Grant Mei and Service Account USE_SCHEMA on main.sales and SELECT on orders ONLY.
	s.exec(`INSERT INTO catalog_grants (securable_type, securable_id, privilege, user_id) VALUES
		('schema', $1, 'USE_SCHEMA', $2), ('table', $3, 'SELECT', $2),
		('schema', $1, 'USE_SCHEMA', $4), ('table', $3, 'SELECT', $4)`,
		salesID, s.mei, ordersID, robotID)

	// Now Mei and Robot see orders, get READ keys, get 403 on READ_WRITE & DELETE/PATCH on orders, and STILL get 404 on salaries!
	for _, who := range []*client{mei, robot} {
		strict[compatible.CatalogTableInfo](who.want(200, "GET", ucAPI+"/tables/main.sales.orders", ""))
		if who.want(200, "GET", ucAPI+"/tables/main.sales.orders/exists", "").at("table_exists") != true {
			t.Fatal("visible table_exists should be true")
		}
		if who.want(200, "GET", ucAPI+"/tables/main.sales.salaries/exists", "").at("table_exists") != false {
			t.Fatal("hidden table_exists should be false")
		}
		list := who.want(200, "GET", ucAPI+"/tables?catalog_name=main&schema_name=sales&omit_columns=true&omit_username=true", "")
		strict[compatible.CatalogListTablesResponse](list)
		if list.texts(list.at("tables"), "name") != "orders" {
			t.Fatalf("visible tables = %v", list.body)
		}
		creds := who.want(200, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", fmt.Sprintf(`{"table_id":%q,"operation":"READ"}`, ordersID))
		strict[compatible.CatalogGenerateTemporaryTableCredentialResponse](creds)
		// Visible table without write/manage rights -> 403 (NOT 404)!
		who.want(403, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", fmt.Sprintf(`{"table_id":%q,"operation":"READ_WRITE"}`, ordersID))
		who.want(403, "DELETE", ucAPI+"/tables/main.sales.orders", "")
		who.want(403, "PATCH", ucAPI+"/tables/main.sales.orders", `{"owner":"mei@example.com"}`)
		// Sibling hidden table salaries -> STILL 404!
		who.want(404, "GET", ucAPI+"/tables/main.sales.salaries", "")
		who.want(404, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", fmt.Sprintf(`{"table_id":%q,"operation":"READ"}`, salariesID))
	}

	// tables.Update returns {} and transfers ownership immediately (cache invalidated).
	upd := ada.want(200, "PATCH", ucAPI+"/tables/main.sales.orders", `{"owner":"mei@example.com"}`)
	if len(upd.body.(map[string]any)) != 0 {
		t.Fatalf("tables.Update should return {}, got %v", upd.body)
	}
	// Mei is now owner -> READ_WRITE credentials succeed immediately!
	strict[compatible.CatalogGenerateTemporaryTableCredentialResponse](
		mei.want(200, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", fmt.Sprintf(`{"table_id":%q,"operation":"READ_WRITE"}`, ordersID)),
	)

	// tables.ListSummaries: SQL LIKE (% / _ / \%) + sorting + cursor pagination across schemas.
	ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"alpha"}`)
	ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"alpha","name":"a_1","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/a_1"}`)
	ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"alpha","name":"ax1","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/ax1"}`)
	// Escaped \_ matches only a_1, not ax1.
	likeRes := ada.want(200, "GET", ucAPI+"/table-summaries?catalog_name=main&schema_name_pattern=a%25&table_name_pattern=a%5C_1", "")
	strict[compatible.CatalogListTableSummariesResponse](likeRes)
	if likeRes.texts(likeRes.at("tables"), "full_name") != "main.alpha.a_1" {
		t.Fatalf("escaped LIKE summaries = %v", likeRes.body)
	}
	// Paginate all 4 tables in main (max_results=2): alpha.a_1, alpha.ax1 | sales.orders, sales.salaries.
	p1 := ada.want(200, "GET", ucAPI+"/table-summaries?catalog_name=main&max_results=2", "")
	strict[compatible.CatalogListTableSummariesResponse](p1)
	if p1.texts(p1.at("tables"), "full_name") != "main.alpha.a_1, main.alpha.ax1" {
		t.Fatalf("page 1 = %v", p1.body)
	}
	nextTok, _ := p1.at("next_page_token").(string)
	if nextTok == "" {
		t.Fatal("expected next_page_token on page 1")
	}
	p2 := ada.want(200, "GET", ucAPI+"/table-summaries?catalog_name=main&max_results=2&page_token="+url.QueryEscape(nextTok), "")
	strict[compatible.CatalogListTableSummariesResponse](p2)
	if p2.texts(p2.at("tables"), "full_name") != "main.sales.orders, main.sales.salaries" || p2.at("next_page_token") != nil {
		t.Fatalf("page 2 = %v", p2.body)
	}

	// Step 6: Promoting Noam to admin gives access; removing admin takes it away on very next request!
	noamID := s.one("SELECT user_id::text FROM users WHERE email = 'noam@example.com'")
	noam.want(404, "GET", ucAPI+"/tables/main.sales.salaries", "")
	ada.want(204, "PUT", "/datawell/1/people/"+noamID, `{"administrator":true}`)
	noam.want(200, "GET", ucAPI+"/tables/main.sales.salaries", "")
	ada.want(204, "PUT", "/datawell/1/people/"+noamID, `{"administrator":false}`)
	noam.want(404, "GET", ucAPI+"/tables/main.sales.salaries", "")

	// Deactivated account immediately loses access (401 on API, false on OPA).
	s.deactivate(s.mei)
	mei.want(401, "GET", ucAPI+"/tables/main.sales.orders", "")

	// Delete table, schema, catalog cleanly.
	ada.want(200, "DELETE", ucAPI+"/tables/main.sales.salaries", "")
	ada.want(404, "GET", ucAPI+"/tables/main.sales.salaries", "")
	ada.want(200, "DELETE", ucAPI+"/schemas/main.alpha", "")
	ada.want(200, "DELETE", ucAPI+"/catalogs/finance", "")
}

func TestWithoutACatalog(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	ada := s.signIn("ada@example.com")
	ada.want(503, "GET", ucAPI+"/catalogs", "")
	ada.want(503, "GET", ucAPI+"/metastore_summary", "")
	ada.want(503, "GET", ucAPI+"/current-metastore-assignment", "")
	ada.want(404, "GET", "/.well-known/openid-configuration", "")
}

func TestReservedCatalogEmailsRefused(t *testing.T) {
	t.Parallel()
	s, ada, _, _, _ := newPeopleSite(t)
	for _, bad := range []string{"datawell@service.invalid", "00000000-0000-0000-0000-000000000001@service.invalid", "foo@SERVICE.INVALID"} {
		if _, err := auth.AddUser(t.Context(), s.db, auth.User{Email: bad, DisplayName: "Bad"}, "correct horse battery"); err == nil {
			t.Errorf("AddUser accepted reserved email %q", bad)
		}
		ada.want(400, "POST", "/datawell/1/people", fmt.Sprintf(`{"email":%q,"name":"Bad"}`, bad))
		ada.want(400, "POST", scimPath+"Users", fmt.Sprintf(`{"userName":%q,"displayName":"Bad"}`, bad))
	}
}

func TestCatalogStrangerAndDeactivatedAll20Operations(t *testing.T) {
	t.Parallel()
	s, _, _, ada, mei, _, _, _ := newCatalogSite(t)
	stranger := s.anonymous()

	ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"sales"}`)
	tbl := ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"orders","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/orders"}`)
	tblID := tbl.at("table_id").(string)

	// Deactivate Mei before hitting all 20 endpoints.
	s.deactivate(s.mei)

	ops := []struct {
		name, method, path, body string
	}{
		{"metastores.Summary", "GET", ucAPI + "/metastore_summary", ""},
		{"metastores.Current", "GET", ucAPI + "/current-metastore-assignment", ""},
		{"catalogs.List", "GET", ucAPI + "/catalogs", ""},
		{"catalogs.Create", "POST", ucAPI + "/catalogs", `{"name":"c1"}`},
		{"catalogs.Get", "GET", ucAPI + "/catalogs/main", ""},
		{"catalogs.Update", "PATCH", ucAPI + "/catalogs/main", `{"comment":"x"}`},
		{"catalogs.Delete", "DELETE", ucAPI + "/catalogs/main", ""},
		{"schemas.List", "GET", ucAPI + "/schemas?catalog_name=main", ""},
		{"schemas.Create", "POST", ucAPI + "/schemas", `{"catalog_name":"main","name":"s1"}`},
		{"schemas.Get", "GET", ucAPI + "/schemas/main.sales", ""},
		{"schemas.Update", "PATCH", ucAPI + "/schemas/main.sales", `{"comment":"x"}`},
		{"schemas.Delete", "DELETE", ucAPI + "/schemas/main.sales", ""},
		{"tables.List", "GET", ucAPI + "/tables?catalog_name=main&schema_name=sales", ""},
		{"tables.Create", "POST", ucAPI + "/tables", `{"catalog_name":"main","schema_name":"sales","name":"t2","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/t2"}`},
		{"tables.Get", "GET", ucAPI + "/tables/main.sales.orders", ""},
		{"tables.Update", "PATCH", ucAPI + "/tables/main.sales.orders", `{"owner":"ada@example.com"}`},
		{"tables.Delete", "DELETE", ucAPI + "/tables/main.sales.orders", ""},
		{"tables.Exists", "GET", ucAPI + "/tables/main.sales.orders/exists", ""},
		{"tables.ListSummaries", "GET", ucAPI + "/table-summaries?catalog_name=main", ""},
		{"temporaryTableCredentials.Generate", "POST", "/api/2.0/unity-catalog/temporary-table-credentials", fmt.Sprintf(`{"table_id":%q,"operation":"READ"}`, tblID)},
	}
	if len(ops) != 20 {
		t.Fatalf("expected 20 operations, got %d", len(ops))
	}
	for _, op := range ops {
		stranger.want(401, op.method, op.path, op.body)
		mei.want(401, op.method, op.path, op.body)
	}
}

func TestCatalogSecurityRegressions(t *testing.T) {
	t.Parallel()
	s, uc, _, ada, mei, _, _, _ := newCatalogSite(t)

	victimID := s.addUser("victim@example.com", "Victim", false)
	s.deactivate(victimID)
	s.addUser("fresh@example.com", "Fresh User", false)

	ada.want(200, "POST", ucAPI+"/catalogs", `{"name":"finance"}`)
	sales := ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"sales"}`)
	salesID := sales.at("schema_id").(string)
	orders := ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"orders","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/orders"}`)
	ordersID := orders.at("table_id").(string)

	// Finding #1: Unprivileged user CANNOT probe deactivated accounts or trigger
	// SCIM provisioning via owner PATCH on hidden OR visible-read-only objects.
	for _, owner := range []string{"victim@example.com", "fresh@example.com"} {
		body := fmt.Sprintf(`{"owner":%q}`, owner)
		// Hidden objects -> 404 (never 400 deactivated oracle).
		mei.want(404, "PATCH", ucAPI+"/catalogs/finance", body)
		mei.want(404, "PATCH", ucAPI+"/schemas/main.sales", body)
		mei.want(404, "PATCH", ucAPI+"/tables/main.sales.orders", body)
		// Visible read-only catalog ("main") -> 403 (never 400 deactivated oracle).
		mei.want(403, "PATCH", ucAPI+"/catalogs/main", body)
	}
	// Grant Mei SELECT on main.sales.orders; PATCH owner still returns 403 and does NOT touch SCIM.
	s.exec(`INSERT INTO catalog_grants (securable_type, securable_id, privilege, user_id) VALUES
		('schema', $1, 'USE_SCHEMA', $2), ('table', $3, 'SELECT', $2)`, salesID, s.mei, ordersID)
	mei.want(403, "PATCH", ucAPI+"/tables/main.sales.orders", `{"owner":"victim@example.com"}`)
	mei.want(403, "PATCH", ucAPI+"/tables/main.sales.orders", `{"owner":"fresh@example.com"}`)
	uc.mu.Lock()
	_, victimProvisioned := uc.users["victim@example.com"]
	_, freshProvisioned := uc.users["fresh@example.com"]
	uc.mu.Unlock()
	if victimProvisioned || freshProvisioned {
		t.Fatalf("unauthorized owner PATCH provisioned SCIM users: victim=%v fresh=%v", victimProvisioned, freshProvisioned)
	}
	// Authorized admin PATCH sends canonical lowercase email to UC.
	ada.want(200, "PATCH", ucAPI+"/tables/main.sales.orders", `{"owner":"Fresh@Example.com"}`)
	uc.mu.Lock()
	gotOwner := uc.tables["main.sales.orders"].Owner
	uc.mu.Unlock()
	if gotOwner != "fresh@example.com" {
		t.Fatalf("canonical owner forwarded to UC = %q, want %q", gotOwner, "fresh@example.com")
	}

	// Finding #3: Storage location overlap with s3a://, main's storage_root,
	// schema's storage_root, and normalized URL forwarding.
	ada.want(400, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"s3a_dup","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3a://datawell/ext/orders"}`)
	ada.want(400, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"in_main","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/main/sub"}`)
	ada.want(400, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"in_main_sch","storage_root":"s3://datawell/main/sch"}`)
	ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"rooted","storage_root":"s3://datawell/ext/rooted"}`)
	ada.want(400, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"rooted","name":"in_sch_root","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/rooted/t1"}`)
	normTbl := ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"sales","name":"normed","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"S3://DataWell/ext/normed//"}`)
	if normTbl.at("storage_location") != "s3://datawell/ext/normed" {
		t.Fatalf("expected normalized storage_location, got %v", normTbl.at("storage_location"))
	}

	// Finding #5: Dot-segment / slash traversal rejected with 400 before UC call.
	ada.want(400, "GET", ucAPI+"/schemas?catalog_name=..", "")
	ada.want(400, "GET", ucAPI+"/schemas?catalog_name=.", "")
	ada.want(400, "GET", ucAPI+"/tables?catalog_name=main&schema_name=..", "")
	ada.want(400, "GET", ucAPI+"/table-summaries?catalog_name=..", "")
	ada.want(400, "GET", ucAPI+"/catalogs/%2e%2e", "")
	ada.want(400, "GET", ucAPI+"/schemas/%2e%2e", "")
	ada.want(400, "GET", ucAPI+"/tables/%2e%2e", "")
	ada.want(400, "POST", ucAPI+"/catalogs", `{"name":".."}`)
	ada.want(400, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"a/b"}`)

	// Finding #5b: Vanished schema during listTableSummaries is skipped instead of failing.
	ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"vanished"}`)
	uc.mu.Lock()
	uc.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && r.URL.Path == ucAPI+"/tables" && r.URL.Query().Get("schema_name") == "vanished" {
			ucErr(w, 404, "SCHEMA_NOT_FOUND", "gone")
			return true
		}
		return false
	}
	uc.mu.Unlock()
	sum := ada.want(200, "GET", ucAPI+"/table-summaries?catalog_name=main", "")
	if !strings.Contains(sum.texts(sum.at("tables"), "full_name"), "main.sales.orders") {
		t.Fatalf("listTableSummaries failed to skip vanished schema: %v", sum.body)
	}

	// Finding #2: canSee propagates 503/500 instead of turning them into 404.
	uc.mu.Lock()
	uc.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, ucAPI+"/catalogs/") {
			ucErr(w, 503, "UNAVAILABLE", "opa down")
			return true
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, ucAPI+"/schemas/") {
			ucErr(w, 503, "UNAVAILABLE", "opa down")
			return true
		}
		return false
	}
	uc.mu.Unlock()
	ada.want(503, "GET", ucAPI+"/schemas?catalog_name=main", "")
	ada.want(503, "GET", ucAPI+"/tables?catalog_name=main&schema_name=sales", "")
	ada.want(503, "GET", ucAPI+"/table-summaries?catalog_name=main", "")
	mei.want(503, "DELETE", ucAPI+"/catalogs/main", "")
	uc.mu.Lock()
	uc.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, ucAPI+"/tables/") {
			ucErr(w, 503, "UNAVAILABLE", "opa down")
			return true
		}
		return false
	}
	uc.mu.Unlock()
	mei.want(503, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", fmt.Sprintf(`{"table_id":%q,"operation":"READ_WRITE"}`, ordersID))
	uc.mu.Lock()
	uc.override = nil
	uc.mu.Unlock()

	// Point #3: Hidden and missing objects MUST return identical 404 JSON bodies
	// across catalogs, schemas, tables, and temporary table credentials!
	same404 := func(what string, hidden, missing reply) {
		t.Helper()
		if !reflect.DeepEqual(hidden.body, missing.body) {
			t.Errorf("%s: hidden 404 = %v, missing 404 = %v (must be identical!)", what, hidden.body, missing.body)
		}
	}
	ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"secret"}`)
	secretTbl := ada.want(200, "POST", ucAPI+"/tables", `{"catalog_name":"main","schema_name":"secret","name":"payroll","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/payroll"}`)
	secretTblID := secretTbl.at("table_id").(string)
	// Catalog hidden vs missing
	same404("GET catalog", mei.want(404, "GET", ucAPI+"/catalogs/finance", ""), mei.want(404, "GET", ucAPI+"/catalogs/no_such_cat", ""))
	same404("PATCH catalog", mei.want(404, "PATCH", ucAPI+"/catalogs/finance", `{"comment":"x"}`), mei.want(404, "PATCH", ucAPI+"/catalogs/no_such_cat", `{"comment":"x"}`))
	same404("DELETE catalog", mei.want(404, "DELETE", ucAPI+"/catalogs/finance", ""), mei.want(404, "DELETE", ucAPI+"/catalogs/no_such_cat", ""))
	same404("listSchemas", mei.want(404, "GET", ucAPI+"/schemas?catalog_name=finance", ""), mei.want(404, "GET", ucAPI+"/schemas?catalog_name=no_such_cat", ""))
	// Schema hidden vs missing
	same404("GET schema", mei.want(404, "GET", ucAPI+"/schemas/main.secret", ""), mei.want(404, "GET", ucAPI+"/schemas/main.no_such_sch", ""))
	same404("PATCH schema", mei.want(404, "PATCH", ucAPI+"/schemas/main.secret", `{"comment":"x"}`), mei.want(404, "PATCH", ucAPI+"/schemas/main.no_such_sch", `{"comment":"x"}`))
	same404("DELETE schema", mei.want(404, "DELETE", ucAPI+"/schemas/main.secret", ""), mei.want(404, "DELETE", ucAPI+"/schemas/main.no_such_sch", ""))
	same404("listTables", mei.want(404, "GET", ucAPI+"/tables?catalog_name=main&schema_name=secret", ""), mei.want(404, "GET", ucAPI+"/tables?catalog_name=main&schema_name=no_such_sch", ""))
	// Table hidden vs missing
	same404("GET table", mei.want(404, "GET", ucAPI+"/tables/main.secret.payroll", ""), mei.want(404, "GET", ucAPI+"/tables/main.secret.no_such_tbl", ""))
	same404("PATCH table", mei.want(404, "PATCH", ucAPI+"/tables/main.secret.payroll", `{"owner":"mei@example.com"}`), mei.want(404, "PATCH", ucAPI+"/tables/main.secret.no_such_tbl", `{"owner":"mei@example.com"}`))
	same404("DELETE table", mei.want(404, "DELETE", ucAPI+"/tables/main.secret.payroll", ""), mei.want(404, "DELETE", ucAPI+"/tables/main.secret.no_such_tbl", ""))
	// Temporary table credentials hidden vs missing
	same404("temp creds",
		mei.want(404, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", fmt.Sprintf(`{"table_id":%q,"operation":"READ"}`, secretTblID)),
		mei.want(404, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", `{"table_id":"no-such-table-id","operation":"READ"}`),
	)

	// Point #5: Deactivated UC SCIM user is reactivated via PUT scim2/Users/{id} with matching id in body!
	reactID := s.addUser("react@example.com", "React User", false)
	reactClient := s.signIn("react@example.com")
	uc.mu.Lock()
	uc.users["react@example.com"] = &ucUser{
		ID: "u-react", Email: "react@example.com", DisplayName: "React User",
		ExternalID: reactID, Active: false,
	}
	uc.mu.Unlock()
	reactClient.want(200, "GET", ucAPI+"/catalogs", "")
	uc.mu.Lock()
	reactActive := uc.users["react@example.com"].Active
	uc.mu.Unlock()
	if !reactActive {
		t.Fatal("deactivated UC SCIM user was not reactivated")
	}

	// Point #1 (case sensitivity end-to-end): Mei owns main.Secret (capital S) ONLY,
	// so Mei must NOT see Ada's table in main.secret (lowercase s)!
	ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"Secret"}`)
	ada.want(200, "PATCH", ucAPI+"/schemas/main.Secret", `{"owner":"mei@example.com"}`)
	mei.want(200, "GET", ucAPI+"/schemas/main.Secret", "")
	mei.want(404, "GET", ucAPI+"/tables/main.secret.payroll", "")

	// Smaller #2: table-summaries carries UC's own page_token without re-reading page 1 of a schema!
	ada.want(200, "POST", ucAPI+"/schemas", `{"catalog_name":"main","name":"paged"}`)
	for i := range 5 {
		ada.want(200, "POST", ucAPI+"/tables", fmt.Sprintf(
			`{"catalog_name":"main","schema_name":"paged","name":"t%d","table_type":"EXTERNAL","data_source_format":"DELTA","storage_location":"s3://datawell/ext/paged_t%d"}`, i, i))
	}
	var seenPageTokens []string
	uc.mu.Lock()
	uc.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && r.URL.Path == ucAPI+"/tables" && r.URL.Query().Get("schema_name") == "paged" {
			seenPageTokens = append(seenPageTokens, r.URL.Query().Get("page_token"))
		}
		return false
	}
	uc.mu.Unlock()
	pg1 := ada.want(200, "GET", ucAPI+"/table-summaries?catalog_name=main&schema_name_pattern=paged&max_results=2", "")
	if pg1.texts(pg1.at("tables"), "full_name") != "main.paged.t0, main.paged.t1" {
		t.Fatalf("paged page 1 = %v", pg1.body)
	}
	pt1, _ := pg1.at("next_page_token").(string)
	pg2 := ada.want(200, "GET", ucAPI+"/table-summaries?catalog_name=main&schema_name_pattern=paged&max_results=2&page_token="+url.QueryEscape(pt1), "")
	if pg2.texts(pg2.at("tables"), "full_name") != "main.paged.t2, main.paged.t3" {
		t.Fatalf("paged page 2 = %v", pg2.body)
	}
	pt2, _ := pg2.at("next_page_token").(string)
	pg3 := ada.want(200, "GET", ucAPI+"/table-summaries?catalog_name=main&schema_name_pattern=paged&max_results=2&page_token="+url.QueryEscape(pt2), "")
	if pg3.texts(pg3.at("tables"), "full_name") != "main.paged.t4" || pg3.at("next_page_token") != nil {
		t.Fatalf("paged page 3 = %v", pg3.body)
	}
	if !reflect.DeepEqual(seenPageTokens, []string{"", "2", "4"}) {
		t.Fatalf("UC page_tokens sent = %v, want [\"\" \"2\" \"4\"] (re-read earlier page!)", seenPageTokens)
	}
	uc.mu.Lock()
	uc.override = nil
	uc.mu.Unlock()
}
