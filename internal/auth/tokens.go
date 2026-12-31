package auth

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// TokenRoutes adds the compatible operations for API tokens: everyone's own, and all of
// them for administrators.
func (s *Service) TokenRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/2.0/token/create", s.Require(s.createOwn))
	mux.HandleFunc("GET /api/2.0/token/list", s.Require(s.listOwn))
	mux.HandleFunc("POST /api/2.0/token/delete", s.Require(s.deleteOwn))
	mux.HandleFunc("POST /api/2.0/token-management/on-behalf-of/tokens", s.Require(s.createForService))
	mux.HandleFunc("GET /api/2.0/token-management/tokens", s.Require(s.listAll))
	mux.HandleFunc("GET /api/2.0/token-management/tokens/{token_id}", s.Require(s.getAny))
	mux.HandleFunc("DELETE /api/2.0/token-management/tokens/{token_id}", s.Require(s.deleteAny))
}

var (
	missingToken = httpapi.Fail(http.StatusNotFound, "The API token was not found.")
	noTokens     = httpapi.Fail(http.StatusForbidden, "You may not use API tokens. Ask an administrator.")
	allTokens    = httpapi.Fail(http.StatusForbidden, "Only an administrator can manage everyone's tokens.")
)

type token struct {
	id, owner, maker int64
	name             string
	created          time.Time
	expires, used    *time.Time
	ownerName        string
	makerName        string
}

func millis(t *time.Time) int64 {
	if t == nil {
		return -1 // never
	}
	return t.UnixMilli()
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// makeToken makes a token for owner, asked for by u. If u came with a token, the new one
// ends with that, and no later. seconds is how long it lasts: 0 is for ever.
func (s *Service) makeToken(ctx context.Context, db querier, u User, owner int64, name string, seconds int64) (token, string, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > 100 {
		return token{}, "", httpapi.Fail(http.StatusBadRequest, "Use a comment of up to 100 characters.")
	}
	if seconds < 0 || seconds > 100*365*24*3600 {
		return token{}, "", httpapi.Fail(http.StatusBadRequest, "lifetime_seconds must be a number of seconds within 100 years.")
	}
	secret := tokenPrefix + newSecret()
	made := token{owner: owner, maker: u.ID, name: name}
	err := db.QueryRow(ctx, `INSERT INTO api_tokens (user_id, name, token_hash, made_by, created_by, expires_at)
		SELECT u.user_id, $2, $3, nullif($4::bigint, 0), $5,
			least(CASE WHEN $6::bigint > 0 THEN now() + $6 * interval '1 second' END, (SELECT expires_at FROM api_tokens WHERE id = $4))
		FROM users u WHERE u.user_id = $1 AND u.active AND access_rank(u.user_id, 'authorization', 'tokens') > 0
			AND ($4 = 0 OR EXISTS (SELECT FROM api_tokens WHERE id = $4))
		FOR SHARE OF u RETURNING id, created_at, expires_at`,
		owner, name, hashSecret(secret), u.Token, u.ID, seconds).Scan(&made.id, &made.created, &made.expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return token{}, "", noTokens
	}
	return made, secret, err
}

func (t token) public() compatible.SettingsPublicTokenInfo {
	id, created, expires := strconv.FormatInt(t.id, 10), t.created.UnixMilli(), millis(t.expires)
	return compatible.SettingsPublicTokenInfo{TokenId: &id, Comment: &t.name, CreationTime: &created, ExpiryTime: &expires}
}

func (t token) full() compatible.SettingsTokenInfo {
	id, created, expires := strconv.FormatInt(t.id, 10), t.created.UnixMilli(), millis(t.expires)
	out := compatible.SettingsTokenInfo{TokenId: &id, Comment: &t.name, CreationTime: &created, ExpiryTime: &expires, OwnerId: &t.owner, CreatedByUsername: &t.makerName, CreatedById: &t.maker}
	if t.used != nil {
		day := t.used.UnixMilli()
		out.LastUsedDay = &day
	}
	return out
}

func (s *Service) tokens(ctx context.Context, where string, args ...any) ([]token, error) {
	rows, err := s.DB.Query(ctx, `SELECT t.id, t.user_id, coalesce(t.created_by, t.user_id), t.name, t.created_at, t.expires_at, t.last_used_at,
			coalesce(o.email::text, o.application_id::text), coalesce(m.email::text, m.application_id::text)
		FROM api_tokens t JOIN users o ON o.user_id = t.user_id JOIN users m ON m.user_id = coalesce(t.created_by, t.user_id)
		WHERE (t.expires_at IS NULL OR t.expires_at > now()) AND `+where+` ORDER BY t.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (t token, err error) {
		return t, row.Scan(&t.id, &t.owner, &t.maker, &t.name, &t.created, &t.expires, &t.used, &t.ownerName, &t.makerName)
	})
}

func (s *Service) createOwn(w http.ResponseWriter, r *http.Request, u User) error {
	in, err := httpapi.Read[compatible.TokensCreateJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	if in.Scopes != nil && len(*in.Scopes) > 0 {
		return httpapi.Fail(http.StatusBadRequest, "DataWell has no tokens for only some operations. Leave out scopes.")
	}
	made, secret, err := s.makeToken(r.Context(), s.DB, u, u.ID, value(in.Comment), value(in.LifetimeSeconds))
	if err != nil {
		return err
	}
	info := made.public()
	httpapi.JSON(w, http.StatusOK, compatible.SettingsCreateTokenResponse{TokenValue: &secret, TokenInfo: &info})
	return nil
}

func value[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}

func (s *Service) listOwn(w http.ResponseWriter, r *http.Request, u User) error {
	found, err := s.tokens(r.Context(), "t.user_id = $1", u.ID)
	if err != nil {
		return err
	}
	infos := make([]compatible.SettingsPublicTokenInfo, len(found))
	for i, t := range found {
		infos[i] = t.public()
	}
	httpapi.JSON(w, http.StatusOK, compatible.SettingsListPublicTokensResponse{TokenInfos: &infos})
	return nil
}

func (s *Service) deleteOwn(w http.ResponseWriter, r *http.Request, u User) error {
	in, err := httpapi.Read[compatible.TokensDeleteJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	return s.removeToken(w, r, in.TokenId, u.ID)
}

// removeToken removes a token of one owner, or of anyone if owner is 0.
func (s *Service) removeToken(w http.ResponseWriter, r *http.Request, text string, owner int64) error {
	id, _ := strconv.ParseInt(text, 10, 64)
	done, err := s.DB.Exec(r.Context(), "DELETE FROM api_tokens WHERE id = $1 AND ($2 = 0 OR user_id = $2)", id, owner)
	if err != nil {
		return err
	}
	if done.RowsAffected() == 0 {
		return missingToken
	}
	httpapi.JSON(w, http.StatusOK, struct{}{})
	return nil
}

// createForService is how a service account gets its token: it can't sign in.
func (s *Service) createForService(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Administrator {
		return allTokens
	}
	in, err := httpapi.Read[compatible.TokenManagementCreateOboTokenJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	var made token
	var secret string
	err = s.Administer(r.Context(), u, func(tx pgx.Tx) error {
		var owner int64
		err := tx.QueryRow(r.Context(), "SELECT user_id FROM users WHERE application_id::text = lower($1) AND NOT removed", in.ApplicationId).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpapi.Fail(http.StatusNotFound, "The service account was not found.")
		}
		if err != nil {
			return err
		}
		made, secret, err = s.makeToken(r.Context(), tx, u, owner, value(in.Comment), value(in.LifetimeSeconds))
		return err
	})
	if err != nil {
		return err
	}
	made.makerName = u.Email
	info := made.full()
	httpapi.JSON(w, http.StatusOK, compatible.SettingsCreateOboTokenResponse{TokenValue: &secret, TokenInfo: &info})
	return nil
}

func (s *Service) listAll(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Administrator {
		return allTokens
	}
	q := r.URL.Query()
	maker, err := strconv.ParseInt(q.Get("created_by_id"), 10, 64)
	if err != nil && q.Get("created_by_id") != "" {
		return httpapi.Fail(http.StatusBadRequest, "created_by_id must be a number.")
	}
	found, err := s.tokens(r.Context(), "($1 = 0 OR m.user_id = $1) AND ($2 = '' OR lower($2) IN (m.email::text, m.application_id::text))", maker, q.Get("created_by_username"))
	if err != nil {
		return err
	}
	infos := make([]compatible.SettingsTokenInfo, len(found))
	for i, t := range found {
		infos[i] = t.full()
	}
	httpapi.JSON(w, http.StatusOK, compatible.SettingsListTokensResponse{TokenInfos: &infos})
	return nil
}

func (s *Service) getAny(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Administrator {
		return allTokens
	}
	found, err := s.tokens(r.Context(), "t.id = $1", httpapi.ID(r, "token_id"))
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return missingToken
	}
	info := found[0].full()
	httpapi.JSON(w, http.StatusOK, compatible.SettingsGetTokenResponse{TokenInfo: &info})
	return nil
}

func (s *Service) deleteAny(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Administrator {
		return allTokens
	}
	return s.removeToken(w, r, r.PathValue("token_id"), 0)
}

// ShortToken lets a command on the server act as an administrator for a while, through the
// API. forget deletes the token.
func ShortToken(ctx context.Context, db *pgxpool.Pool, email, name string, lasts time.Duration) (secret string, forget func(), err error) {
	if lasts < time.Second {
		return "", nil, errors.New("the token has to last for a second or more") // 0 would be for ever
	}
	s := &Service{DB: db}
	var id int64
	err = db.QueryRow(ctx, "SELECT user_id FROM users WHERE email_matches(email, $1) AND active AND NOT removed AND administrator", email).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, errors.New("no administrator has this email address")
	}
	if err != nil {
		return "", nil, err
	}
	made, secret, err := s.makeToken(ctx, db, User{ID: id}, id, name, int64(lasts/time.Second))
	if err != nil {
		return "", nil, err
	}
	return secret, func() {
		ctx, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer done()
		_, _ = db.Exec(ctx, "DELETE FROM api_tokens WHERE id = $1", made.id) // it ends by itself too
	}, nil
}
