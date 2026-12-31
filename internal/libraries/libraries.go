// Package libraries decides which Python packages people's code gets, and writes the
// exact versions down. internal/packages fetches them, in a program of its own. The
// design is docs/superpowers/specs/2026-12-31-k3-libraries-design.md.
package libraries

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/packages"
	"github.com/occupysaas/datawell/internal/sealed"
)

// Fetcher gets packages from the internet. packages.Client is the real one.
type Fetcher interface {
	Target(ctx context.Context) (string, error)
	Resolve(ctx context.Context, from packages.Source, asked []string, before []packages.Package) ([]packages.Package, error)
	Fetch(ctx context.Context, from packages.Source, all []packages.Package) ([]packages.Licence, error)
	Give(ctx context.Context, from packages.Source, all []packages.Package, environment string) (string, error)
}

// Service prepares packages.
type Service struct {
	DB   *pgxpool.Pool
	Auth *auth.Service // for the settings
	// Fetcher is nil if installing packages isn't set up.
	Fetcher Fetcher
	Key     *sealed.Key // for the source's password, or nil
}

// List is what a request for packages led to.
type List struct {
	ID       string
	Packages []packages.Package
	Licences []packages.Licence
	from     packages.Source
	asked    []string
}

// Refused says why packages can't be had, for the person who asked.
type Refused struct {
	Message string
	// Names are those that the rules forbid. Without them, the others may be fine.
	// They can also be packages that nobody asked for, but that others need.
	Names []string
}

func (e Refused) Error() string { return e.Message }

type settings struct {
	from           packages.Source
	secret         []byte
	onlyApproved   bool
	refuseLicences bool
}

const pypi = "https://pypi.org/simple"

// place is what a password is sealed for. With the address in it, nobody who changes
// the address in the database gets the password sent there.
func place(url string) string { return "package source " + url }

type signIn struct{ User, Password string }

func (s *Service) settings(ctx context.Context) (c settings, err error) {
	var days int
	if err := s.DB.QueryRow(ctx, "SELECT url, secret, hosts, min_age_days, only_approved, refuse_marked FROM library_settings").
		Scan(&c.from.URL, &c.secret, &c.from.Hosts, &days, &c.onlyApproved, &c.refuseLicences); err != nil {
		return c, err
	}
	if c.from.URL == "" {
		c.from = packages.Source{URL: pypi, Hosts: []string{"files.pythonhosted.org:443"}, Age: time.Duration(days) * 24 * time.Hour}
	}
	if c.secret == nil {
		return c, nil
	}
	in, err := s.open(c)
	if err != nil {
		// Trying again doesn't help, so it isn't like a source that doesn't answer.
		slog.Error("the password of the package source can't be read", "error", err)
		return c, Refused{Message: "The password of the package source can't be read. An administrator has to enter it again."}
	}
	c.from.User, c.from.Password = in.User, in.Password
	return c, nil
}

func (s *Service) open(c settings) (in signIn, err error) {
	if s.Key == nil {
		return in, errors.New("DATAWELL_ENCRYPTION_KEY is not set")
	}
	raw, err := s.Key.Open(place(c.from.URL), c.secret)
	if err != nil {
		return in, err
	}
	if json.Unmarshal(raw, &in) != nil { // whose error could quote it
		return in, errors.New("it isn't one that DataWell saved")
	}
	return in, nil
}

// Read reads names and versions, and refuses those that aren't approved.
func Read(ctx context.Context, db access.Querier, asked []string) ([]packages.Want, error) {
	wants, err := packages.Read(asked)
	if err != nil {
		return nil, Refused{Message: sentence(err.Error())}
	}
	names := make([]string, len(wants))
	for i, w := range wants {
		names[i] = w.Name
	}
	rows, err := db.Query(ctx, `SELECT DISTINCT n FROM unnest($1::text[]) n, library_settings WHERE only_approved
		AND NOT EXISTS (SELECT FROM library_names WHERE name = n AND approved) ORDER BY n`, names)
	if err != nil {
		return nil, err
	}
	missing, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		return nil, Refused{"An administrator has to approve these packages first: " + some(missing) + ".", missing}
	}
	return wants, nil
}

// Prepare finds the exact packages for what was asked for, and fetches them. The
// same names give the same packages, also much later. Versions from the list before,
// which may be empty, stay if they can. It fails with Refused if the request itself
// is why.
func (s *Service) Prepare(ctx context.Context, asked []string, before string) (l List, err error) {
	wants, err := Read(ctx, s.DB, asked)
	if err != nil {
		return l, err
	}
	lines := make([]string, len(wants))
	for i, w := range wants {
		lines[i] = w.Line
	}
	c, err := s.settings(ctx)
	if err != nil {
		return l, err
	}
	target, err := s.Fetcher.Target(ctx)
	if err != nil {
		return l, err
	}
	l, err = s.find(ctx, c.from.URL, target, lines)
	if errors.Is(err, pgx.ErrNoRows) {
		l, err = s.make(ctx, c.from, target, lines, before)
	}
	if err != nil {
		return l, refused(err)
	}
	l.from, l.asked = c.from, lines
	return l, nil
}

// Give puts a list into an environment, and returns the name of its folder there.
// The administrators' rules count as they are now, because fetching takes a while and
// the list can be an old one. If they change while it is put in, it lies there, but
// nobody is told to use it.
func (s *Service) Give(ctx context.Context, l List, environment string) (string, error) {
	if err := s.allowed(ctx, l); err != nil {
		return "", err
	}
	folder, err := s.Fetcher.Give(ctx, l.from, l.Packages, environment)
	if err != nil {
		return "", refused(err)
	}
	return folder, s.allowed(ctx, l)
}

func (s *Service) allowed(ctx context.Context, l List) error {
	if _, err := Read(ctx, s.DB, l.asked); err != nil {
		return err
	}
	c, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if c.from.URL != l.from.URL {
		return errors.New("the package source was changed meanwhile")
	}
	if c.refuseLicences {
		return s.licences(ctx, l)
	}
	return nil
}

func digest(url, target string, lines []string) []byte {
	// None of them can have a line break.
	sum := sha256.Sum256([]byte(url + "\n" + target + "\n" + strings.Join(lines, "\n")))
	return sum[:]
}

func (s *Service) find(ctx context.Context, url, target string, lines []string) (l List, err error) {
	err = s.DB.QueryRow(ctx, "SELECT list_id::text, packages, licences FROM library_lists WHERE digest = $4 AND url = $1 AND target = $2 AND asked = $3", url, target, lines, digest(url, target, lines)).
		Scan(&l.ID, &l.Packages, &l.Licences)
	return l, err
}

func (s *Service) make(ctx context.Context, from packages.Source, target string, lines []string, before string) (l List, err error) {
	var kept []packages.Package
	if before != "" {
		// Versions from another source or for another Python may not exist here.
		err := s.DB.QueryRow(ctx, "SELECT packages FROM library_lists WHERE list_id = $1 AND url = $2 AND target = $3", before, from.URL, target).Scan(&kept)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return l, err
		}
	}
	all, err := s.Fetcher.Resolve(ctx, from, lines, kept)
	if errors.Is(err, packages.ErrInvalid) && kept != nil {
		all, err = s.Fetcher.Resolve(ctx, from, lines, nil) // the two can't agree
	}
	if err != nil {
		return l, err
	}
	licences, err := s.Fetcher.Fetch(ctx, from, all)
	if err != nil {
		return l, err
	}
	// If somebody else was faster, theirs counts.
	if _, err := s.DB.Exec(ctx, "INSERT INTO library_lists (url, target, asked, packages, licences, digest) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING",
		from.URL, target, lines, all, licences, digest(from.URL, target, lines)); err != nil {
		return l, err
	}
	return s.find(ctx, from.URL, target, lines)
}

func (s *Service) licences(ctx context.Context, l List) error {
	rows, err := s.DB.Query(ctx, "SELECT name FROM library_names WHERE accepted")
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	accepted := map[string]bool{}
	for _, n := range names {
		accepted[n] = true
	}
	var wrong, forbidden []string
	for _, p := range l.Licences {
		if !p.Kind.Marked() || accepted[p.Name] {
			continue
		}
		said := p.Licence
		if said == "" {
			said = "not stated"
		}
		wrong, forbidden = append(wrong, p.Name+" ("+said+")"), append(forbidden, p.Name)
	}
	if wrong == nil {
		return nil
	}
	return Refused{"An administrator has to accept the licences of these packages first: " + some(wrong) + ".", forbidden}
}

func refused(err error) error {
	if errors.Is(err, packages.ErrInvalid) {
		return Refused{Message: sentence(err.Error())}
	}
	return err
}

func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + strings.TrimSuffix(s[1:], ".") + "."
}

// some names the first ones, because there can be hundreds.
func some(all []string) string {
	if more := len(all) - 10; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(all[:10], ", "), more)
	}
	return strings.Join(all, ", ")
}
