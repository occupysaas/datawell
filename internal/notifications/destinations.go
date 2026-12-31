// Package notifications tells people about jobs, by email and through webhooks.
// Whoever runs jobs adds messages with Queue, and this package sends them.
package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	netmail "net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/mail"
	"github.com/occupysaas/datawell/internal/outbound"
	"github.com/occupysaas/datawell/internal/sealed"
)

// Service keeps the destinations and sends the messages.
type Service struct {
	DB   *pgxpool.Pool
	Auth *auth.Service
	// Mail is nil if email isn't set up.
	Mail *mail.Sender
	// Key encrypts the addresses of webhooks. Without it there are none.
	Key *sealed.Key
	// Networks are the private ones that webhooks may reach.
	Networks outbound.Networks
	// URL is the site's address, for links. Without it messages have none.
	URL string
}

const (
	email   = compatible.SettingsDestinationType("EMAIL")
	slack   = compatible.SettingsDestinationType("SLACK")
	webhook = compatible.SettingsDestinationType("WEBHOOK")

	path          = "/api/2.0/notification-destinations"
	mostAddresses = 50
	mostPage      = 100
)

// Routes adds the compatible operations.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+path, s.Auth.Require(s.list))
	mux.HandleFunc("POST "+path, s.Auth.Require(s.create))
	mux.HandleFunc("GET "+path+"/{id}", s.Auth.Require(s.get))
	mux.HandleFunc("PATCH "+path+"/{id}", s.Auth.Require(s.update))
	mux.HandleFunc("DELETE "+path+"/{id}", s.Auth.Require(s.remove))
	mux.HandleFunc("GET /datawell/1/notification-destination", s.Auth.Require(s.managed))
	mux.HandleFunc("POST /datawell/1/notification-destination/{id}/test", s.Auth.Require(s.test))
}

// target is what secret holds.
type target struct {
	URL      string `json:"url"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

type destination struct {
	id, name  string
	kind      compatible.SettingsDestinationType
	addresses []string
	secret    []byte
	signIn    bool
}

func bad(message string) error { return httpapi.Fail(http.StatusBadRequest, message) }

var (
	missing   = httpapi.Fail(http.StatusNotFound, "The notification destination was not found.")
	adminOnly = httpapi.Fail(http.StatusForbidden, "Only administrators can do this.")
	shape     = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
)

// idOf reads the ID in the path. Anything that isn't one belongs to nothing.
func idOf(r *http.Request) (string, error) {
	id := strings.ToLower(r.PathValue("id"))
	if !shape.MatchString(id) {
		return "", missing
	}
	return id, nil
}

// request is the body of create and update.
type request struct {
	Name   *string                    `json:"display_name"`
	Config *compatible.SettingsConfig `json:"config"`
}

func (in request) name() (string, error) {
	name := ""
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
	}
	if name == "" || utf8.RuneCountInString(name) > 255 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", bad("display_name must have 1 to 255 characters on one line.")
	}
	return name, nil
}

func text(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// addresses checks email addresses and leaves out repeated ones.
func addresses(all []string) (out []string, err error) {
	for _, a := range all {
		a = strings.ToLower(strings.TrimSpace(a))
		parsed, err := netmail.ParseAddress(a)
		if err != nil || parsed.Address != a || len(a) > 254 {
			return nil, bad("Each email address must look like someone@example.com.")
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	if len(out) > mostAddresses {
		return nil, bad("Use up to " + strconv.Itoa(mostAddresses) + " email addresses.")
	}
	return out, nil
}

// read checks a config. t is empty for email.
func (s *Service) read(c *compatible.SettingsConfig) (kind compatible.SettingsDestinationType, to []string, t target, err error) {
	if c == nil {
		return "", nil, t, bad("config is needed.")
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", nil, t, err
	}
	var given map[string]json.RawMessage
	if err := json.Unmarshal(raw, &given); err != nil {
		return "", nil, t, err
	}
	if len(given) != 1 {
		return "", nil, t, bad("config must have exactly one kind of destination: email, slack or generic_webhook.")
	}
	switch {
	case c.Email != nil:
		if c.Email.Addresses != nil {
			to, err = addresses(*c.Email.Addresses)
		}
		if err == nil && len(to) == 0 {
			err = bad("Give at least one email address.")
		}
		return email, to, t, err
	case c.Slack != nil:
		if text(c.Slack.OauthToken) != "" || text(c.Slack.ChannelId) != "" {
			return "", nil, t, bad("DataWell reaches Slack through an incoming webhook only. Leave out oauth_token and channel_id.")
		}
		kind, t.URL = slack, text(c.Slack.Url)
	case c.GenericWebhook != nil:
		w := c.GenericWebhook
		kind, t = webhook, target{URL: text(w.Url), Username: text(w.Username), Password: text(w.Password)}
		if (t.Username == "") != (t.Password == "") {
			return "", nil, t, bad("Give both username and password, or neither.")
		}
		if strings.Contains(t.Username, ":") || len(t.Username)+len(t.Password) > 2048 ||
			strings.ContainsFunc(t.Username+t.Password, unicode.IsControl) {
			return "", nil, t, bad("The username or password has characters that can't be sent, or is too long.")
		}
	default:
		for name := range given {
			return "", nil, t, bad("DataWell can't send to " + name + " yet. Use email, slack or generic_webhook.")
		}
	}
	return kind, nil, t, s.checkURL(t.URL)
}

// checkURL never repeats the address, because it is a secret.
func (s *Service) checkURL(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(address) > 2048 {
		return bad("url must be an address such as https://hooks.example.com/abc, without a name or password in it.")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || len(s.Networks) == 0) {
		return bad("url must begin with https://.")
	}
	return nil
}

func (s *Service) seal(id string, kind compatible.SettingsDestinationType, t target) ([]byte, error) {
	if kind == email {
		return nil, nil
	}
	if s.Key == nil {
		return nil, bad("Webhooks aren't set up on this server. Whoever runs it has to set DATAWELL_ENCRYPTION_KEY.")
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	return s.Key.Seal(place(id), raw), nil
}

func place(id string) string { return "notification destination " + id }

// api shows a destination. Only administrators see more than its name and type.
func (d destination) api(administrator bool) compatible.SettingsNotificationDestination {
	out := compatible.SettingsNotificationDestination{Id: &d.id, DisplayName: &d.name, DestinationType: &d.kind}
	if !administrator {
		return out
	}
	out.Config = &compatible.SettingsConfig{}
	switch d.kind {
	case email:
		out.Config.Email = &compatible.SettingsEmailConfig{Addresses: &d.addresses}
	case slack:
		out.Config.Slack = &compatible.SettingsSlackConfig{UrlSet: new(true)}
	case webhook:
		out.Config.GenericWebhook = &compatible.SettingsGenericWebhookConfig{UrlSet: new(true), UsernameSet: &d.signIn, PasswordSet: &d.signIn}
	}
	return out
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func find(ctx context.Context, db querier, id, lock string) (d destination, err error) {
	err = db.QueryRow(ctx, `SELECT destination_id::text, name, type, addresses, secret, sign_in
		FROM notification_destinations WHERE destination_id = $1`+lock, id).Scan(&d.id, &d.name, &d.kind, &d.addresses, &d.secret, &d.signIn)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, missing
	}
	return d, err
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if !u.Administrator {
		return adminOnly
	}
	in, err := httpapi.Read[request](w, r)
	if err != nil {
		return err
	}
	name, err := in.name()
	if err != nil {
		return err
	}
	kind, to, t, err := s.read(in.Config)
	if err != nil {
		return err
	}
	ctx := r.Context()
	d := destination{name: name, kind: kind, addresses: to, signIn: t.Username != ""}
	err = s.Auth.Administer(ctx, u, func(tx pgx.Tx) error {
		// The ID is part of what is encrypted, so it comes first.
		if err := tx.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&d.id); err != nil {
			return err
		}
		if d.secret, err = s.seal(d.id, kind, t); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO notification_destinations (destination_id, name, type, addresses, secret, sign_in)
			VALUES ($1, $2, $3, coalesce($4::text[], '{}'), $5, $6)`, d.id, d.name, string(d.kind), d.addresses, d.secret, d.signIn)
		return err
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, d.api(true))
	return nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, u auth.User) error {
	id, err := idOf(r)
	if err != nil {
		return err
	}
	d, err := find(r.Context(), s.DB, id, "")
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, d.api(u.Administrator))
	return nil
}

// update changes the name, the config or both. A config replaces the whole earlier
// one: keeping the old password for a new address would send it there.
func (s *Service) update(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if !u.Administrator {
		return adminOnly
	}
	id, err := idOf(r)
	if err != nil {
		return err
	}
	in, err := httpapi.Read[request](w, r)
	if err != nil {
		return err
	}
	if in.Name == nil && in.Config == nil {
		return bad("Give display_name, config or both.")
	}
	var name string
	if in.Name != nil {
		if name, err = in.name(); err != nil {
			return err
		}
	}
	var kind compatible.SettingsDestinationType
	var to []string
	var t target
	if in.Config != nil {
		if kind, to, t, err = s.read(in.Config); err != nil {
			return err
		}
	}
	ctx := r.Context()
	var d destination
	err = s.Auth.Administer(ctx, u, func(tx pgx.Tx) (err error) {
		if d, err = find(ctx, tx, id, " FOR UPDATE"); err != nil {
			return err
		}
		if in.Name != nil {
			d.name = name
		}
		if in.Config != nil {
			if kind != d.kind {
				return bad("The type of a destination can't change. Make a new one instead.")
			}
			d.addresses, d.signIn = to, t.Username != ""
			if d.secret, err = s.seal(id, kind, t); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE notification_destinations SET name = $2, addresses = coalesce($3::text[], '{}'), secret = $4, sign_in = $5
			WHERE destination_id = $1`, id, d.name, d.addresses, d.secret, d.signIn)
		return err
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, d.api(true))
	return nil
}

func (s *Service) remove(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if !u.Administrator {
		return adminOnly
	}
	id, err := idOf(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = s.Auth.Administer(ctx, u, func(tx pgx.Tx) error {
		done, err := tx.Exec(ctx, "DELETE FROM notification_destinations WHERE destination_id = $1", id)
		if err != nil {
			return err
		}
		if done.RowsAffected() == 0 {
			return missing
		}
		// Emails that only this list asked for would take up room in the queue.
		_, err = tx.Exec(ctx, `DELETE FROM notifications n WHERE done_at IS NULL AND NOT direct AND $1 = ANY(through)
			AND NOT EXISTS (SELECT FROM notification_destinations d WHERE d.destination_id = ANY(n.through))`, id)
		return err
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, struct{}{})
	return nil
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ auth.User) error {
	q := r.URL.Query()
	size := mostPage
	if q.Get("page_size") != "" {
		n, err := strconv.Atoi(q.Get("page_size"))
		if err != nil || n < 0 {
			return bad("page_size must be a whole number that isn't negative.")
		}
		if n > 0 {
			size = min(n, mostPage)
		}
	}
	// The token is the last ID of the page before.
	after := q.Get("page_token")
	if after != "" && !shape.MatchString(after) {
		return bad("page_token isn't from an answer of this operation.")
	}
	rows, err := s.DB.Query(r.Context(), `SELECT destination_id::text, name, type FROM notification_destinations
		WHERE $1 = '' OR destination_id > nullif($1, '')::uuid ORDER BY destination_id LIMIT $2`, after, size+1)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (d compatible.SettingsListNotificationDestinationsResult, err error) {
		err = row.Scan(&d.Id, &d.DisplayName, &d.DestinationType)
		return d, err
	})
	if err != nil {
		return err
	}
	out := compatible.SettingsListNotificationDestinationsResponse{}
	if len(all) > size {
		all = all[:size]
		out.NextPageToken = all[size-1].Id
	}
	out.Results = &all
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}
