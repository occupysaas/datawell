package libraries

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/packages"
)

const (
	mostHosts    = 20
	mostApproved = 2000
)

var (
	adminOnly = httpapi.Fail(http.StatusForbidden, "Only an administrator can do this.")
	hostName  = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	plainName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)
)

// Routes adds the settings for administrators.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /datawell/1/library-settings", s.Auth.Require(s.show))
	mux.HandleFunc("PUT /datawell/1/library-settings", s.Auth.Require(s.change))
}

// revision changes with every setting and name, so that nobody saves over what
// somebody else changed meanwhile.
const revision = `SELECT md5(concat_ws(' ', (SELECT s::text FROM library_settings s),
	(SELECT string_agg(l::text, ' ' ORDER BY name) FROM library_names l)))`

func (s *Service) show(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if !u.Administrator {
		return adminOnly
	}
	out := api.LibrarySettings{Ready: s.Fetcher != nil, KeepsPasswords: s.Key != nil}
	if err := s.DB.QueryRow(r.Context(), `SELECT url, secret IS NOT NULL, hosts, min_age_days, only_approved, refuse_marked,
			ARRAY(SELECT name FROM library_names WHERE approved ORDER BY name), ARRAY(SELECT name FROM library_names WHERE accepted ORDER BY name), (`+revision+`)
		FROM library_settings`).
		Scan(&out.Url, &out.SignIn, &out.Hosts, &out.MinAgeDays, &out.OnlyApproved, &out.RefuseMarked, &out.Approved, &out.Accepted, &out.Revision); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func wrong(field, message string) error { return httpapi.Invalid(map[string]string{field: message}) }

// address reads the address of a source. Without https, its packages could be
// exchanged on the way, and its password read.
func address(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", true
	}
	at, err := url.Parse(text)
	if err != nil || at.Scheme != "https" || at.User != nil || at.RawQuery != "" || at.ForceQuery || at.Fragment != "" || len(text) > 1000 {
		return "", false
	}
	name, ok := host(at.Host)
	if !ok {
		return "", false
	}
	at.Host = strings.TrimSuffix(name, ":443")
	return strings.TrimRight(at.String(), "/"), true
}

// host reads a name with an optional port, and gives it one.
func host(text string) (string, bool) {
	name, port, has := strings.Cut(strings.ToLower(strings.TrimSpace(text)), ":")
	if !has {
		port = "443"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || len(name) > 253 || !hostName.MatchString(name) {
		return "", false
	}
	return name + ":" + strconv.Itoa(n), true
}

// ofPyPI says if a host belongs to PyPI. As a source of one's own, the minimum age
// wouldn't count for it.
func ofPyPI(host string) bool {
	name, _, _ := strings.Cut(host, ":")
	name = strings.TrimSuffix(name, ".")
	return slices.ContainsFunc([]string{"pypi.org", "pythonhosted.org", "pypi.python.org"}, func(own string) bool {
		return name == own || strings.HasSuffix(name, "."+own)
	})
}

func plain(all []string) ([]string, bool) {
	names := []string{}
	for _, n := range all {
		n = strings.TrimSpace(n)
		if len(n) > 200 || !plainName.MatchString(n) {
			return nil, false
		}
		names = append(names, packages.Name(n))
	}
	slices.Sort(names)
	names = slices.Compact(names)
	return names, len(names) <= mostApproved
}

func (s *Service) change(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if !u.Administrator {
		return adminOnly
	}
	in, err := httpapi.Read[api.LibrarySettingsChange](w, r)
	if err != nil {
		return err
	}
	source, ok := address(in.Url)
	if !ok {
		return wrong("url", "Enter an address that begins with https://, without a password in it.")
	}
	if at, err := url.Parse(source); err != nil || ofPyPI(at.Host) {
		return wrong("url", "Leave this empty to use PyPI.")
	}
	hosts := []string{}
	for _, h := range in.Hosts {
		h, ok := host(h)
		if !ok || ofPyPI(h) {
			return wrong("hosts", "Enter names such as files.example.com or files.example.com:8443.")
		}
		hosts = append(hosts, h)
	}
	if slices.Sort(hosts); source == "" {
		hosts = []string{} // PyPI's are known
	}
	if hosts = slices.Compact(hosts); len(hosts) > mostHosts {
		return wrong("hosts", "Enter at most 20.")
	}
	if in.MinAgeDays < 0 || in.MinAgeDays > 365 {
		return wrong("minAgeDays", "Enter a number from 0 to 365.")
	}
	approved, ok := plain(in.Approved)
	if !ok {
		return wrong("approved", "Enter up to 2000 names, without versions.")
	}
	accepted, ok := plain(in.Accepted)
	if !ok {
		return wrong("accepted", "Enter up to 2000 names, without versions.")
	}
	var secret []byte
	if user, password := in.Username, in.Password; user != nil || password != nil {
		switch {
		case user == nil || password == nil || *user == "" || *password == "":
			return wrong("signIn", "Enter both the user name and the password, or neither.")
		case source == "":
			return wrong("signIn", "PyPI needs no password.")
		case s.Key == nil:
			return wrong("signIn", "This server can't keep a password, because DATAWELL_ENCRYPTION_KEY is not set.")
		case len(*user)+len(*password) > 4000 || strings.Contains(*user, ":") || strings.ContainsAny(*user+*password, "\r\n\x00"):
			return wrong("signIn", "This user name or password can't be used.")
		}
		raw, err := json.Marshal(signIn{*user, *password})
		if err != nil {
			return err
		}
		secret = s.Key.Seal(place(source), raw)
	}
	ctx := r.Context()
	if err := s.Auth.Administer(ctx, u, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT FROM library_settings FOR UPDATE"); err != nil {
			return err
		}
		var now string // read after the lock, which may have waited for another change
		if err := tx.QueryRow(ctx, revision).Scan(&now); err != nil {
			return err
		}
		if now != in.Revision {
			return httpapi.Fail(http.StatusConflict, "Somebody else changed these settings. Read them again first.")
		}
		if in.KeepSignIn && secret == nil {
			// It is sealed for its address, so another one can't get it.
			var same bool
			if err := tx.QueryRow(ctx, "SELECT secret, url = $1 FROM library_settings", source).Scan(&secret, &same); err != nil {
				return err
			}
			if secret != nil && !same {
				return wrong("signIn", "Enter the user name and password again, because the address is another one.")
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE library_settings SET url = $1, secret = $2, hosts = $3, min_age_days = $4, only_approved = $5, refuse_marked = $6",
			source, secret, hosts, in.MinAgeDays, in.OnlyApproved, in.RefuseMarked); err != nil {
			return err
		}
		return saveNames(ctx, tx, approved, accepted)
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// saveNames changes only what is different, so that the history shows just that.
func saveNames(ctx context.Context, tx pgx.Tx, approved, accepted []string) error {
	if _, err := tx.Exec(ctx, "DELETE FROM library_names WHERE name <> ALL ($1) AND name <> ALL ($2)", approved, accepted); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO library_names AS l (name, approved, accepted)
		SELECT n, n = ANY ($1), n = ANY ($2) FROM (SELECT unnest($1::text[]) UNION SELECT unnest($2::text[])) x (n)
		ON CONFLICT (name) DO UPDATE SET approved = excluded.approved, accepted = excluded.accepted
		WHERE (l.approved, l.accepted) IS DISTINCT FROM (excluded.approved, excluded.accepted)`, approved, accepted)
	return err
}
