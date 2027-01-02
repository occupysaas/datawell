// Command datawell runs the DataWell server and manages its accounts.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/catalog"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/files"
	"github.com/occupysaas/datawell/internal/jobs"
	"github.com/occupysaas/datawell/internal/libraries"
	"github.com/occupysaas/datawell/internal/mail"
	"github.com/occupysaas/datawell/internal/notebooks"
	"github.com/occupysaas/datawell/internal/notifications"
	"github.com/occupysaas/datawell/internal/outbound"
	"github.com/occupysaas/datawell/internal/packages"
	"github.com/occupysaas/datawell/internal/runner"
	"github.com/occupysaas/datawell/internal/s3"
	"github.com/occupysaas/datawell/internal/sealed"
	"github.com/occupysaas/datawell/internal/secrets"
	"github.com/occupysaas/datawell/internal/server"
	"github.com/occupysaas/datawell/internal/sql"
	"github.com/occupysaas/datawell/internal/store"
	"github.com/occupysaas/datawell/web"
	"golang.org/x/term"
)

// version is set by scripts/build-release.sh and the Dockerfile.
var version = "dev"

const usage = `Usage:
  datawell                                         run the server
  datawell add-user -email ADDRESS -name NAME [-admin]
                                                      add an account; asks for the password
  datawell add-sample-data -email ADDRESS             add tables of a made-up shop to a running DataWell, as
                                                      this administrator
  datawell allow-passwords                         let people sign in with passwords again
  datawell check-files                             ask storage for every file the database names and list
                                                      the ones that are missing
  datawell version                                 print the version
  datawell help                                    print this text

Settings, from the environment:
  DATAWELL_DATABASE_URL        the PostgreSQL database
  DATAWELL_ADDR                the address to listen on, 127.0.0.1:8080 by default
  DATAWELL_URL                 the site's public address, needed behind a proxy, for HTTPS or OpenID Connect
  DATAWELL_PROXIES             networks of your proxies, such as 172.18.0.0/16. Their X-Forwarded-For
                                  header says where a request comes from, which limits sign-in attempts
  DATAWELL_OIDC_ISSUER         provider URL, paired with DATAWELL_OIDC_CLIENT_ID
  DATAWELL_OIDC_CLIENT_ID      registered client ID
  DATAWELL_OIDC_CLIENT_SECRET  leave empty for a public client
  DATAWELL_OIDC_NAME           button label, single sign-on by default
  DATAWELL_OIDC_GROUPS_CLAIM   claim with someone's groups, groups by default. A dot goes into a claim
  DATAWELL_OIDC_SCOPES         more scopes to ask for, separated by spaces
  DATAWELL_OIDC_SIGN_OUT       true to go on to the provider after signing out, to sign out there too
  DATAWELL_OIDC_PROVIDERS      IDs of more providers, such as partners. Each has the settings above
                                  with its ID in the name, such as DATAWELL_OIDC_PARTNERS_ISSUER
  DATAWELL_S3_URL              address of the bucket for files, such as https://s3.example.com/bucket
                                  or https://bucket.s3.example.com; without it files stay in the database
  DATAWELL_S3_REGION           region of the bucket
  DATAWELL_S3_ACCESS_KEY       access key for the bucket, paired with DATAWELL_S3_SECRET_KEY
  DATAWELL_S3_SECRET_KEY       secret key for the bucket
  DATAWELL_S3_KEEP_DAYS        days to keep an object after its file is deleted, 7 by default
  DATAWELL_SMTP_ADDR           mail server, such as smtp.example.com:587, for sending email
  DATAWELL_SMTP_FROM           sender, such as DataWell <datawell@example.com>
  DATAWELL_SMTP_USERNAME       leave empty if the server needs no sign-in
  DATAWELL_SMTP_PASSWORD       paired with DATAWELL_SMTP_USERNAME
  DATAWELL_SMTP_TLS            off for a server on a private network without TLS
  DATAWELL_SMTP_OAUTH_TOKEN_URL      token endpoint for sign-in with OAuth, such as https://login.example.com/oauth/token
  DATAWELL_SMTP_OAUTH_CLIENT_ID      client ID at the token endpoint, with the secret below
  DATAWELL_SMTP_OAUTH_CLIENT_SECRET  client secret at the token endpoint
  DATAWELL_SMTP_OAUTH_SCOPES         scopes to ask for, separated by spaces
  DATAWELL_SMTP_OAUTH_REFRESH_TOKEN  refresh token, when one was got elsewhere; without it the client
                                        credentials grant is used
  DATAWELL_ENCRYPTION_KEY      32 random bytes in Base64, from openssl rand -base64 32, that encrypt the
                                  addresses of webhooks and the password of a package source in the
                                  database. Keep a copy apart from backups
  DATAWELL_NOTIFICATION_NETWORKS  private networks that webhooks may reach, such as 10.1.0.0/16
  DATAWELL_RUNNER_SOCKET       socket file of the runner, which starts environments for people's code;
                                  without it no code runs. docs/user-code.md has the rules
  DATAWELL_PACKAGES_SOCKET     socket file of the program that fetches Python packages; without it
                                  nobody can install any
  DATAWELL_IDLE_MINUTES        after how many minutes an unused cluster stops, from 10 to 43200, or 0 for
                                  never (default 60); a cluster can have a number of its own
  DATAWELL_MAX_RUN_HOURS       how long one query or cell may run, from 1 to 720 hours (default 24)
  DATAWELL_CATALOG_URL         address of Unity Catalog, such as http://catalog:8080; without it
                                  catalog operations answer that the catalog isn't set up
  DATAWELL_CATALOG_ISSUER      issuer address written into catalog identity tokens, such as http://datawell:8080
  DATAWELL_CATALOG_SIGNING_KEY_FILE  PEM file (or comma-separated files during rotation) with the RS256 key
                                  for catalog identity tokens; the first signs and all are published
  DATAWELL_CATALOG_POLICY_ADDR internal address for Unity Catalog's permission questions, such as :8081;
                                  never publish this port
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch args := os.Args[1:]; {
	case len(args) == 0:
		err = run(ctx, func(string) {})
	case args[0] == "add-user":
		err = addUser(ctx, args[1:], os.Stdin, os.Stdout)
	case args[0] == "add-sample-data":
		err = addSampleData(ctx, args[1:], os.Stdout)
	case args[0] == "allow-passwords" && len(args) == 1:
		err = allowPasswords(ctx, os.Stdout)
	case args[0] == "check-files" && len(args) == 1:
		err = checkFiles(ctx, os.Stdout)
	case args[0] == "version":
		fmt.Println(version)
	case args[0] == "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		slog.Error("datawell stopped", "error", err)
		os.Exit(1)
	}
}

func openStore(ctx context.Context) (*pgxpool.Pool, error) {
	address := os.Getenv("DATAWELL_DATABASE_URL")
	if address == "" {
		return nil, errors.New("set DATAWELL_DATABASE_URL to a PostgreSQL database, such as postgres://user:password@localhost:5432/datawell")
	}
	return store.Open(ctx, address)
}

// siteURL checks DATAWELL_URL.
func siteURL() (string, error) {
	text := strings.TrimSuffix(os.Getenv("DATAWELL_URL"), "/")
	if text == "" {
		return "", nil
	}
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || text != u.Scheme+"://"+u.Host {
		return "", errors.New("DATAWELL_URL must look like https://datawell.example.com, without a path")
	}
	return text, nil
}

// unencrypted says whether passwords leave the computer without HTTPS.
func unencrypted(site string) bool {
	u, err := url.Parse(site)
	if err != nil || u.Scheme != "http" {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return u.Hostname() != "localhost" && (err != nil || !ip.IsLoopback())
}

// storageClient reads the bucket's settings. It returns nil if none are set.
func storageClient() (*s3.Client, error) {
	return s3.New(s3.Config{
		URL:       os.Getenv("DATAWELL_S3_URL"),
		Region:    os.Getenv("DATAWELL_S3_REGION"),
		AccessKey: os.Getenv("DATAWELL_S3_ACCESS_KEY"),
		SecretKey: os.Getenv("DATAWELL_S3_SECRET_KEY"),
	})
}

// s3KeepDays reads DATAWELL_S3_KEEP_DAYS.
func s3KeepDays() (int, error) {
	text := os.Getenv("DATAWELL_S3_KEEP_DAYS")
	if text == "" {
		return 7, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 1 {
		return 0, errors.New("DATAWELL_S3_KEEP_DAYS must be a whole number of days, 1 or more")
	}
	return n, nil
}

// run serves until ctx is cancelled, then lets open requests finish. It calls
// ready with the site's address once requests are accepted.
func run(ctx context.Context, ready func(address string)) error {
	site, err := siteURL()
	if err != nil {
		return err
	}
	if unencrypted(site) {
		slog.Warn("DATAWELL_URL has no HTTPS, so others on the way can read passwords: see docs/security.md")
	}
	sender, err := mail.New(mail.Config{
		Addr:     os.Getenv("DATAWELL_SMTP_ADDR"),
		From:     os.Getenv("DATAWELL_SMTP_FROM"),
		Username: os.Getenv("DATAWELL_SMTP_USERNAME"),
		Password: os.Getenv("DATAWELL_SMTP_PASSWORD"),
		TLS:      os.Getenv("DATAWELL_SMTP_TLS"),
		OAuth: mail.OAuth{
			TokenURL:     os.Getenv("DATAWELL_SMTP_OAUTH_TOKEN_URL"),
			ClientID:     os.Getenv("DATAWELL_SMTP_OAUTH_CLIENT_ID"),
			ClientSecret: os.Getenv("DATAWELL_SMTP_OAUTH_CLIENT_SECRET"),
			Scopes:       strings.Fields(os.Getenv("DATAWELL_SMTP_OAUTH_SCOPES")),
			RefreshToken: os.Getenv("DATAWELL_SMTP_OAUTH_REFRESH_TOKEN"),
		},
	}, site)
	if err != nil {
		return err
	}
	providers, err := auth.ReadOIDC(os.Environ())
	if err != nil {
		return err
	}
	bucket, err := storageClient()
	if err != nil {
		return err
	}
	keep, err := s3KeepDays()
	if err != nil {
		return err
	}
	proxies, err := outbound.ReadNetworks(os.Getenv("DATAWELL_PROXIES"))
	if err != nil {
		return fmt.Errorf("DATAWELL_PROXIES: %w", err)
	}
	key, err := sealed.Read(os.Getenv("DATAWELL_ENCRYPTION_KEY"))
	if err != nil {
		return fmt.Errorf("DATAWELL_ENCRYPTION_KEY %w", err)
	}
	private, err := outbound.ReadNetworks(os.Getenv("DATAWELL_NOTIFICATION_NETWORKS"))
	if err != nil {
		return fmt.Errorf("DATAWELL_NOTIFICATION_NETWORKS: %w", err)
	}
	addr := os.Getenv("DATAWELL_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer func() { _ = ln.Close() }()
	db, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	stored := &files.Service{DB: db, Store: bucket, KeepDays: keep}
	var environments compute.Runner
	if socket := os.Getenv("DATAWELL_RUNNER_SOCKET"); socket != "" {
		environments = runner.Client{Socket: socket}
	}
	var pythonPackages *libraries.Service
	if socket := os.Getenv("DATAWELL_PACKAGES_SOCKET"); socket != "" {
		pythonPackages = &libraries.Service{DB: db, Fetcher: packages.Client{Socket: socket}, Key: key}
	}
	limits, err := clusterLimits()
	if err != nil {
		return err
	}
	catClient, policyAddr, err := catalogClient(db, site)
	if err != nil {
		return err
	}
	var policyLn net.Listener
	if policyAddr != "" {
		policyLn, err = net.Listen("tcp", policyAddr)
		if err != nil {
			return fmt.Errorf("listen catalog policy: %w", err)
		}
		defer func() { _ = policyLn.Close() }()
	}
	messages := &notifications.Service{DB: db, URL: site, Mail: sender, Key: key, Networks: private}
	handler, err := server.New(server.Config{
		App: web.Dist(), DB: db, URL: site, Mail: sender, OIDC: providers, S3: bucket, Proxies: proxies, Runner: environments, Libraries: pythonPackages, Limits: limits, Notifications: messages, Catalog: catClient,
	})
	if err != nil {
		return err
	}
	working, stop := context.WithCancel(ctx)
	var work sync.WaitGroup
	// Before the database closes, so that the last message is finished.
	defer func() { stop(); work.Wait() }()
	work.Go(func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			if _, err := db.Exec(working, "SELECT expire_audit()"); err != nil && working.Err() == nil {
				slog.Error("expire administrative history", "error", err)
			}
			select {
			case <-working.Done():
				return
			case <-ticker.C:
			}
		}
	})
	work.Go(func() { stored.Run(working) })
	work.Go(func() { messages.Run(working) })
	work.Go(func() { (&compute.Service{DB: db, Runner: environments, Limits: limits}).Run(working) })
	work.Go(func() {
		(&compute.Service{DB: db, Runner: environments, Libraries: pythonPackages}).RunLibraries(working)
	})
	work.Go(func() {
		(&sql.Service{DB: db, Compute: &compute.Service{DB: db, Runner: environments, Limits: limits}}).Run(working)
	})
	work.Go(func() {
		cells := &notebooks.Service{Secrets: &secrets.Service{DB: db, Key: key}, DB: db, Compute: &compute.Service{DB: db, Runner: environments, Limits: limits, Libraries: pythonPackages}, Libraries: pythonPackages}
		if environments != nil {
			cells.Dial = environments.Notebook
			cells.DialSQL = environments.Dial
		}
		if catClient != nil {
			cells.Settings = catClient.SparkSettings
		}
		jobs.Run(working, cells)
	})
	work.Go(func() { (&notebooks.Service{DB: db}).Run(working) })
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	var policySrv *http.Server
	failed := make(chan error, 2)
	if policyLn != nil {
		policySrv = &http.Server{
			Handler:           catClient.PolicyHandler(),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       2 * time.Minute,
		}
		slog.Info("catalog policy listener is ready", "address", "http://"+policyLn.Addr().String())
		go func() { failed <- policySrv.Serve(policyLn) }()
	}
	address := "http://" + ln.Addr().String()
	slog.Info("datawell is ready", "address", address)
	ready(address)

	go func() { failed <- srv.Serve(ln) }()
	var serveErr error
	select {
	case serveErr = <-failed:
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if policySrv != nil {
		_ = policySrv.Shutdown(shutdown)
	}
	if serveErr != nil {
		return fmt.Errorf("serve: %w", serveErr)
	}
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shut down: %w", err)
	}
	return nil
}

// catalogClient reads the Unity Catalog settings. It returns nil if none are set.
func catalogClient(db *pgxpool.Pool, site string) (*catalog.Client, string, error) {
	baseURL := strings.TrimSpace(os.Getenv("DATAWELL_CATALOG_URL"))
	issuer := strings.TrimSpace(os.Getenv("DATAWELL_CATALOG_ISSUER"))
	keyFiles := strings.TrimSpace(os.Getenv("DATAWELL_CATALOG_SIGNING_KEY_FILE"))
	policyAddr := strings.TrimSpace(os.Getenv("DATAWELL_CATALOG_POLICY_ADDR"))
	if baseURL == "" && issuer == "" && keyFiles == "" && policyAddr == "" {
		return nil, "", nil
	}
	if baseURL == "" {
		return nil, "", errors.New("set DATAWELL_CATALOG_URL to Unity Catalog's address, such as http://catalog:8080")
	}
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, "", errors.New("DATAWELL_CATALOG_URL must be an http or https address")
	}
	if issuer == "" {
		issuer = site
	}
	if issuer == "" {
		return nil, "", errors.New("set DATAWELL_CATALOG_ISSUER to the issuer address for catalog identity tokens, such as http://datawell:8080")
	}
	iu, err := url.Parse(strings.TrimSuffix(issuer, "/"))
	if err != nil || (iu.Scheme != "http" && iu.Scheme != "https") || iu.Hostname() == "" {
		return nil, "", errors.New("DATAWELL_CATALOG_ISSUER must be an http or https address")
	}
	if keyFiles == "" {
		return nil, "", errors.New("set DATAWELL_CATALOG_SIGNING_KEY_FILE to the PEM signing key file")
	}
	keys, err := catalog.LoadKeyFiles(strings.Split(keyFiles, ",")...)
	if err != nil {
		return nil, "", err
	}
	return catalog.NewClient(baseURL, issuer, os.Getenv("DATAWELL_CATALOG_AUDIENCE"), keys, db), policyAddr, nil
}

// addUser adds an account. This is how the
// first administrator is made.
func addUser(ctx context.Context, args []string, in *os.File, out io.Writer) error {
	var u auth.User
	flags := flag.NewFlagSet("add-user", flag.ContinueOnError)
	flags.StringVar(&u.Email, "email", "", "email address, used to sign in")
	flags.StringVar(&u.DisplayName, "name", "", "name that other people see")
	flags.BoolVar(&u.Administrator, "admin", false, "may see and change everything")
	if err := flags.Parse(args); err != nil {
		return err
	}
	password, err := readPassword(in, out)
	if err != nil {
		return fmt.Errorf("read the password: %w", err)
	}
	db, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	id, err := auth.AddUser(ctx, db, u, password)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Added %s with user ID %d\n", u.Email, id)
	return err
}

// allowPasswords undoes the setting that only lets people in through a provider.
func allowPasswords(ctx context.Context, out io.Writer) error {
	db, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := auth.AllowPasswords(ctx, db); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "People can sign in with a password again. To add an administrator with one, use datawell add-user -admin.")
	return err
}

// checkFiles asks storage about every file that the database says is there.
func checkFiles(ctx context.Context, out io.Writer) error {
	bucket, err := storageClient()
	if err != nil {
		return err
	}
	if bucket == nil {
		return errors.New("set DATAWELL_S3_URL, DATAWELL_S3_REGION, DATAWELL_S3_ACCESS_KEY and DATAWELL_S3_SECRET_KEY to check files in storage")
	}
	db, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	missing, total, err := files.MissingFiles(ctx, db, bucket)
	if err != nil {
		return err
	}
	for _, f := range missing {
		if _, err := fmt.Fprintf(out, "Missing: file %d %q, object %s\n", f.ID, f.Name, f.Key); err != nil {
			return err
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%d of %d files are missing from storage", len(missing), total)
	}
	_, err = fmt.Fprintf(out, "All %d files are in storage.\n", total)
	return err
}

// readPassword asks at a terminal without showing the password. Otherwise it
// reads one line.
func readPassword(in *os.File, out io.Writer) (string, error) {
	return readSecret(in, out, "Password (at least 12 characters): ")
}

func readSecret(in *os.File, out io.Writer, prompt string) (string, error) {
	if fd := int(in.Fd()); term.IsTerminal(fd) {
		_, _ = fmt.Fprint(out, prompt)
		password, err := term.ReadPassword(fd)
		_, _ = fmt.Fprintln(out)
		return string(password), err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return strings.TrimRight(line, "\r\n"), err
}

// clusterLimits reads the settings for clusters.
func clusterLimits() (compute.Limits, error) {
	number := func(name string, usual int, valid func(int) bool, must string) (int, error) {
		text := os.Getenv(name)
		if text == "" {
			return usual, nil
		}
		n, err := strconv.Atoi(text)
		if err != nil || !valid(n) {
			return 0, fmt.Errorf("%s must be %s", name, must)
		}
		return n, nil
	}
	idle, err := number("DATAWELL_IDLE_MINUTES", 60, compute.ValidIdle, "between 10 and 43200, or 0 for never")
	if err != nil {
		return compute.Limits{}, err
	}
	hours, err := number("DATAWELL_MAX_RUN_HOURS", 24, func(n int) bool { return n >= 1 && n <= 720 }, "between 1 and 720")
	return compute.Limits{IdleMinutes: idle, MaxRun: time.Duration(hours) * time.Hour}, err
}
