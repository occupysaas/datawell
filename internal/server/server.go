// Package server is DataWell's HTTP surface: the health check, the API and the web
// app.
package server

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/netip"
	"path"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/catalog"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/jobs"
	"github.com/occupysaas/datawell/internal/libraries"
	"github.com/occupysaas/datawell/internal/mail"
	"github.com/occupysaas/datawell/internal/notebooks"
	"github.com/occupysaas/datawell/internal/notifications"
	"github.com/occupysaas/datawell/internal/people"
	"github.com/occupysaas/datawell/internal/s3"
	"github.com/occupysaas/datawell/internal/scim"
	"github.com/occupysaas/datawell/internal/secrets"
	"github.com/occupysaas/datawell/internal/sql"
	"github.com/occupysaas/datawell/internal/workspace"
)

// Config is what the server needs.
type Config struct {
	// App holds the built web app, with index.html at its root.
	App fs.FS
	DB  *pgxpool.Pool
	// URL is the site's public address without a final slash. If it's empty,
	// links use the address of each request.
	URL string
	// OIDC lists the sign-in providers, in the order of their buttons.
	OIDC []auth.OIDCConfig
	// Mail is nil if email isn't set up.
	Mail *mail.Sender
	// Proxies are the networks of proxies whose X-Forwarded-For is true.
	Proxies []netip.Prefix
	// S3 is the bucket that files move to. Nil keeps every file in the database.
	S3 *s3.Client
	// Notifications tells people about jobs. Without it no webhooks can be
	// added.
	Notifications *notifications.Service
	// Runner starts environments. Nil means that running code isn't set up.
	Runner compute.Runner
	// Libraries prepares Python packages. Nil means that it isn't set up.
	Libraries *libraries.Service
	// Limits are those for clusters.
	Limits compute.Limits
	// Catalog talks to Unity Catalog. Nil means that the catalog isn't set up.
	Catalog *catalog.Client
}

// New returns the handler for the whole site.
func New(c Config) (http.Handler, error) {
	if c.DB != nil && c.S3 == nil {
		var stored bool
		if err := c.DB.QueryRow(context.Background(), "SELECT EXISTS (SELECT 1 FROM files WHERE storage_key IS NOT NULL)").Scan(&stored); err != nil {
			return nil, err
		}
		if stored {
			return nil, errors.New("the database has files in storage, but DATAWELL_S3_URL is not set. Set DATAWELL_S3_URL, DATAWELL_S3_REGION, DATAWELL_S3_ACCESS_KEY and DATAWELL_S3_SECRET_KEY, or restore a backup from before files moved to storage.")
		}
	}
	origin := func(r *http.Request) string {
		if c.URL != "" {
			return c.URL
		}
		return "http://" + r.Host
	}
	// Browsers send the session cookie by themselves, so another site must not
	// be able to make them change anything here.
	crossOrigin := http.NewCrossOriginProtection()
	if c.URL != "" {
		if err := crossOrigin.AddTrustedOrigin(c.URL); err != nil {
			return nil, err
		}
	}
	crossOrigin.SetDenyHandler(httpapi.Handle(func(http.ResponseWriter, *http.Request) error {
		return httpapi.Fail(http.StatusForbidden, "Requests from another site are not allowed.")
	}))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpapi.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	accounts := &auth.Service{DB: c.DB, Origin: origin, Mail: c.Mail, Proxies: c.Proxies}
	accounts.Routes(mux)
	if err := accounts.OIDCRoutes(mux, c.URL, c.OIDC); err != nil {
		return nil, err
	}
	accounts.PeopleRoutes(mux)
	accounts.OIDCAdminRoutes(mux)
	accounts.EmailRoutes(mux)
	accounts.TokenRoutes(mux)
	(&people.Service{DB: c.DB, Auth: accounts}).Routes(mux)
	(&scim.Service{DB: c.DB, Auth: accounts}).Routes(mux)
	(&access.Service{DB: c.DB, Auth: accounts}).Routes(mux)
	environments := &compute.Service{DB: c.DB, Auth: accounts, Runner: c.Runner, Libraries: c.Libraries, Limits: c.Limits}
	environments.Routes(mux)
	pythonPackages := libraries.Service{DB: c.DB}
	if c.Libraries != nil {
		pythonPackages = *c.Libraries
	} else if c.Notifications != nil { // the settings can be made before it is set up
		pythonPackages.Key = c.Notifications.Key
	}
	pythonPackages.Auth = accounts
	pythonPackages.Routes(mux)
	statements := &sql.Service{DB: c.DB, Auth: accounts, Compute: environments}
	if c.Runner != nil {
		statements.Dial = c.Runner.Dial
	}
	if c.Catalog != nil {
		statements.Settings = c.Catalog.SparkSettings
	}
	statements.Routes(mux)
	kept := &secrets.Service{DB: c.DB, Auth: accounts}
	if c.Notifications != nil {
		kept.Key = c.Notifications.Key
	}
	kept.Routes(mux)
	cells := &notebooks.Service{Secrets: kept, DB: c.DB, Auth: accounts, Compute: environments, Libraries: c.Libraries, Settings: statements.Settings}
	if c.Runner != nil {
		cells.Dial = c.Runner.Notebook
	}
	cells.Routes(mux)
	(&workspace.Service{DB: c.DB, Auth: accounts}).Routes(mux)
	(&jobs.Service{DB: c.DB, Auth: accounts}).Routes(mux)
	(&catalog.Service{DB: c.DB, Auth: accounts, Client: c.Catalog}).Routes(mux)
	if c.Catalog != nil && c.Catalog.Keys != nil {
		c.Catalog.Keys.DiscoveryRoutes(mux, c.Catalog.Issuer)
	}
	told := notifications.Service{DB: c.DB}
	if c.Notifications != nil {
		told = *c.Notifications
	}
	told.Auth = accounts
	told.Routes(mux)
	// API paths never fall back to the web app: a client that asks for a
	// missing endpoint must not get a page with status 200.
	// Programs also look for their settings under /.well-known/.
	for _, prefix := range []string{"/datawell/", "/api/", "/.well-known/"} {
		mux.HandleFunc(prefix, httpapi.Handle(func(http.ResponseWriter, *http.Request) error {
			return &httpapi.Error{Status: http.StatusNotFound, Code: "ENDPOINT_NOT_FOUND", Message: "There is nothing at this address."}
		}))
	}
	mux.Handle("/", webApp(c.App))
	return inTime(secureHeaders(crossOrigin.Handler(mux), strings.HasPrefix(c.URL, "https://")), grace), nil
}

// webApp serves the built files. Any other path gets index.html, because the
// web app does its own routing.
func webApp(app fs.FS) http.Handler {
	files := http.FileServerFS(app)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if info, err := fs.Stat(app, name); err == nil && !info.IsDir() && name != "index.html" {
			if strings.HasPrefix(name, "assets/") {
				// Vite puts a content hash in these names.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		index, err := fs.ReadFile(app, "index.html")
		if err != nil {
			http.Error(w, "The web app has not been built. Run `npm run build` in web/ and build the server again.", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	})
}

// secureHeaders limits what a page can load and who can use it. https is for a
// site with such an address: browsers then never go there without it.
func secureHeaders(next http.Handler, https bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=(), payment=(), usb=()")
		if https {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}
