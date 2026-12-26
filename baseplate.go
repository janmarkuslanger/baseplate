// Package baseplate is a monolithic CMS that customer projects embed as a
// Go module:
//
//	app := baseplate.New(baseplate.Config{Theme: theme})
//	app.Use(forms.New())
//	app.Main()
//
// The resulting binary serves the admin, builds the static site and
// handles dynamic endpoints such as form submissions.
package baseplate

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	netmail "net/mail"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/janmarkuslanger/baseplate/build"
	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/internal/admin"
	"github.com/janmarkuslanger/baseplate/internal/auth"
	"github.com/janmarkuslanger/baseplate/internal/devreload"
	"github.com/janmarkuslanger/baseplate/internal/fileserver"
	"github.com/janmarkuslanger/baseplate/internal/mcp"
	"github.com/janmarkuslanger/baseplate/internal/media"
	"github.com/janmarkuslanger/baseplate/mail"
	"github.com/janmarkuslanger/baseplate/plugin"
	"github.com/janmarkuslanger/baseplate/storage"
	"github.com/janmarkuslanger/baseplate/storage/sqlite"
)

// Config configures an App. Every field can be overridden by an
// environment variable (see LoadEnv), so one binary runs on any host.
type Config struct {
	// Addr is the listen address of `serve` (BASEPLATE_ADDR, default ":8080").
	Addr string
	// DataDir holds the SQLite database and uploaded media
	// (BASEPLATE_DATA_DIR, default "./data").
	DataDir string
	// DistDir receives the static build (BASEPLATE_DIST_DIR, default "./dist").
	DistDir string
	// Theme contains "templates/" and optionally "assets/" and "public/"
	// (copied 1:1 to the site root).
	Theme fs.FS
	// ThemeDir reads the theme from disk instead of Theme
	// (BASEPLATE_THEME_DIR), so template changes apply without a restart.
	// Default with Dev: "./theme", when it exists.
	ThemeDir string
	// Dev serves every page live from the saved drafts and reloads it in the
	// browser when the theme changes
	// (BASEPLATE_DEV=1 or `serve --dev`).
	Dev bool
	// SMTP configures outgoing mail (BASEPLATE_SMTP_HOST, _PORT, _USER,
	// _PASSWORD, _FROM). Without a host, mails are only logged.
	SMTP mail.SMTPConfig
	// SecureCookies sets the Secure flag on the admin session cookie; enable
	// it behind an HTTPS proxy (BASEPLATE_SECURE_COOKIES=1).
	SecureCookies bool
	// BuildOnPublish rebuilds the static site in the background after
	// published content changes (BASEPLATE_BUILD_ON_PUBLISH=1).
	BuildOnPublish bool
	// AdminLocale is the admin language (BASEPLATE_ADMIN_LOCALE, default
	// "de"). The core ships the "de" catalog (i18n/locales); other locales
	// need a catalog, missing keys fall back to German.
	AdminLocale string
	// TrustedProxyHeader names a header carrying the client IP, e.g.
	// "X-Forwarded-For" (BASEPLATE_TRUSTED_PROXY_HEADER). Rate limits use it
	// instead of the connection address; the last address in the header
	// counts. Only set it behind exactly one proxy that sets or appends the
	// header. Default: off.
	TrustedProxyHeader string
	// Store overrides the storage adapter. Default: SQLite in DataDir.
	Store storage.Store
	// Mailer overrides the mailer built from SMTP.
	Mailer mail.Mailer
	Logger *slog.Logger
}

// LoadEnv applies BASEPLATE_* environment variables on top of c.
func (c *Config) LoadEnv() {
	str := func(key string, dst *string) {
		if v := os.Getenv(key); v != "" {
			*dst = v
		}
	}
	str("BASEPLATE_ADDR", &c.Addr)
	str("BASEPLATE_DATA_DIR", &c.DataDir)
	str("BASEPLATE_DIST_DIR", &c.DistDir)
	str("BASEPLATE_THEME_DIR", &c.ThemeDir)
	str("BASEPLATE_SMTP_HOST", &c.SMTP.Host)
	str("BASEPLATE_SMTP_USER", &c.SMTP.Username)
	str("BASEPLATE_SMTP_PASSWORD", &c.SMTP.Password)
	str("BASEPLATE_SMTP_FROM", &c.SMTP.From)
	str("BASEPLATE_TRUSTED_PROXY_HEADER", &c.TrustedProxyHeader)
	str("BASEPLATE_ADMIN_LOCALE", &c.AdminLocale)
	if v, err := strconv.Atoi(os.Getenv("BASEPLATE_SMTP_PORT")); err == nil {
		c.SMTP.Port = v
	}
	if v := os.Getenv("BASEPLATE_BUILD_ON_PUBLISH"); v != "" {
		c.BuildOnPublish = v == "1" || v == "true"
	}
	if v := os.Getenv("BASEPLATE_DEV"); v != "" {
		c.Dev = v == "1" || v == "true"
	}
	if v := os.Getenv("BASEPLATE_SECURE_COOKIES"); v != "" {
		c.SecureCookies = v == "1" || v == "true"
	}
}

func (c *Config) defaults() {
	if c.Addr == "" {
		c.Addr = ":8080"
	}
	if c.DataDir == "" {
		c.DataDir = "./data"
	}
	if c.DistDir == "" {
		c.DistDir = "./dist"
	}
	if c.SMTP.Port == 0 {
		c.SMTP.Port = 587
	}
	if c.Logger == nil {
		c.Logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
}

// resolveTheme picks the theme filesystem: ThemeDir (or "./theme" in Dev, if
// present) from disk, otherwise Theme. dir is empty for the latter.
func (c *Config) resolveTheme() (theme fs.FS, dir string, err error) {
	dir = c.ThemeDir
	if dir == "" && c.Dev {
		if fi, serr := os.Stat("theme"); serr == nil && fi.IsDir() {
			dir = "theme"
		}
	}
	if dir == "" {
		return c.Theme, "", nil
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return nil, "", fmt.Errorf("theme dir: %w", err)
	}
	if !fi.IsDir() {
		return nil, "", fmt.Errorf("theme dir %s is not a directory", dir)
	}
	return os.DirFS(dir), dir, nil
}

// App is one customer site: configuration, plugins and, after Setup, the
// wired registry, builder and admin.
type App struct {
	cfg      Config
	plugins  []plugin.Plugin
	devFlag  bool   // `serve --dev`
	themeDir string // theme directory read from disk, if any

	// Set by setup.
	Registry *plugin.Registry
	Builder  *build.Builder
	auth     *auth.Manager
	admin    *admin.Admin
	mcp      *mcp.Server
}

// New returns an App for cfg; add plugins with Use, then call Main.
func New(cfg Config) *App { return &App{cfg: cfg} }

// Use adds plugins. They are registered in order after the core.
func (a *App) Use(ps ...plugin.Plugin) *App {
	a.plugins = append(a.plugins, ps...)
	return a
}

// Main runs the CLI with os.Args and exits on error.
func (a *App) Main() {
	if err := a.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

const usage = `usage: <binary> <command>

commands:
  serve [--dev]    start the admin and API server; --dev renders pages
                   live from drafts and reloads them on theme changes
  build            build the static site into the dist directory
  migrate          apply database migrations
  backup DIR       copy the database and the media library to DIR, also while
                   the server runs; applies no migrations
  user add EMAIL   create an admin user (password is read from stdin)
  mcp              serve the content to an AI agent over MCP on stdin and
                   stdout; it reads entries and saves drafts, never publishes
                   (serve offers the same at /mcp for agents with an API key)
`

// Run executes one CLI command.
func (a *App) Run(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stdout, usage)
		return nil
	}
	if args[0] == "serve" {
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		fs.SetOutput(stdout)
		fs.BoolVar(&a.devFlag, "dev", false, "reload the entry preview when the theme changes")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
	}
	if args[0] == "backup" { // before Setup, which migrates the database
		return a.backupCmd(ctx, args[1:], stdout)
	}
	if err := a.Setup(ctx); err != nil {
		return err
	}
	defer a.Close()

	switch args[0] {
	case "serve":
		return a.serve(ctx)
	case "build":
		res, err := a.Builder.Build(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "built %d pages into %s in %s\n", res.Pages, a.cfg.DistDir, res.Duration.Round(time.Millisecond))
		return nil
	case "migrate":
		fmt.Fprintln(stdout, "migrations applied")
		return nil
	case "user":
		return a.userCmd(ctx, args[1:], stdin, stdout)
	case "mcp":
		// stdout carries the protocol: everything else goes to the logger.
		return a.mcp.Serve(ctx, stdin, stdout)
	}
	fmt.Fprint(stdout, usage)
	return fmt.Errorf("unknown command %q", args[0])
}

// Setup opens storage, registers plugins, runs migrations and wires the
// admin. Run calls it; call it yourself only to use Handler directly (custom
// servers, tests), and Close afterwards. Migrations run on every start so
// updates apply automatically.
func (a *App) Setup(ctx context.Context) (err error) {
	a.cfg.LoadEnv()
	a.cfg.defaults()
	c := &a.cfg
	if a.devFlag {
		c.Dev = true
	}
	theme, themeDir, err := c.resolveTheme()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.DataDir, 0o755); err != nil {
		return err
	}
	st := c.Store
	if st == nil {
		st, err = sqlite.Open(filepath.Join(c.DataDir, dbFile))
		if err != nil {
			return fmt.Errorf("open database: %w", err)
		}
		// Close the database opened here if a later step fails; a store
		// from Config stays with its owner.
		defer func() {
			if err == nil {
				return
			}
			if cerr := st.Close(); cerr != nil {
				err = errors.Join(err, fmt.Errorf("close database: %w", cerr))
			}
		}()
	}
	mailer := c.Mailer
	if mailer == nil {
		if c.SMTP.Host != "" {
			mailer = mail.SMTP{Config: c.SMTP}
		} else {
			mailer = mail.LogMailer{Logger: c.Logger}
		}
	}
	clientIP := plugin.RemoteIP
	if c.TrustedProxyHeader != "" {
		clientIP = plugin.ProxyIP(c.TrustedProxyHeader)
	}
	mediaStore := media.Store{Dir: filepath.Join(c.DataDir, mediaName)}
	reg := plugin.NewRegistry(plugin.Services{Store: st, Mailer: mailer, Logger: c.Logger, ClientIP: clientIP, Media: mediaStore})
	if err := reg.Use(fields.Core{}); err != nil {
		return err
	}
	if err := reg.Use(a.plugins...); err != nil {
		return err
	}
	if err := reg.Schema.Check(); err != nil {
		return err
	}
	if err := st.Migrate(ctx, append(append([]storage.Migration{}, storage.CoreMigrations...), reg.Migrations()...)); err != nil {
		return err
	}
	if err := st.UseSchema(ctx, reg.Schema); err != nil {
		return err
	}
	for _, m := range reg.DataMigrations() {
		if err := st.RunOnce(ctx, m.Name, m.Run); err != nil {
			return err
		}
	}
	a.Registry = reg
	a.Builder = &build.Builder{Reg: reg, Theme: theme, DistDir: c.DistDir, MediaDir: mediaStore.Dir}
	a.auth = &auth.Manager{Store: st, SecureCookies: c.SecureCookies, Logger: c.Logger}
	a.admin = &admin.Admin{Reg: reg, Auth: a.auth, Media: mediaStore, Builder: a.Builder, Logger: c.Logger, Lang: c.AdminLocale, BuildOnPublish: c.BuildOnPublish}
	a.mcp = mcp.New(reg, a.Builder, c.AdminLocale, c.Logger)
	a.themeDir = themeDir
	a.admin.DevReload = c.Dev && themeDir != ""
	if err := a.admin.Init(); err != nil {
		a.admin.Close() // stops background builds Init may have started
		return err
	}
	return nil
}

// Close stops background builds and releases the storage opened by Setup.
func (a *App) Close() error {
	if a.admin != nil {
		a.admin.Close()
	}
	return a.Registry.Store.Close()
}

// Handler returns the HTTP handler of the server: admin, media, MCP for
// agents with an API key, plugin routes, and a preview of the last build
// at /.
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	a.admin.Mount(mux)
	mux.Handle(mcp.Path, a.mcp.HTTPHandler(a.mcpCaller))
	for _, rt := range a.Registry.Routes() {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	site := http.Handler(fileserver.New(os.DirFS(a.cfg.DistDir)))
	if a.cfg.Dev {
		site = a.devSite(site)
		if a.themeDir != "" {
			mux.Handle("GET "+devreload.Path, devreload.Handler(a.themeDir))
		}
	}
	mux.Handle("/", a.Registry.Guarded(site))
	return securityHeaders(mux)
}

// mcpCaller authenticates an MCP request by its API key. A key acts for
// its user and may save drafts only with ScopeWrite.
func (a *App) mcpCaller(r *http.Request) (mcp.Caller, bool, error) {
	k, u, err := a.auth.APIKey(r)
	if err != nil || k == nil {
		return mcp.Caller{}, false, err
	}
	return mcp.Caller{UserID: u.ID, ReadOnly: k.Scope != auth.ScopeWrite}, true, nil
}

// devSite serves the site of `serve --dev`: pages render on request from the
// saved drafts with the theme on disk, and the theme's assets/ and public/
// come straight from the theme. Everything else falls back to the build in
// DistDir.
func (a *App) devSite(dist http.Handler) http.Handler {
	// Files of the theme, looked up by URL path: "assets/..." keeps its
	// prefix, "public/..." maps to the site root.
	type source struct {
		fsys fs.FS
		h    http.Handler
		trim string
	}
	var sources []source
	if a.Builder.Theme != nil {
		if sub, err := fs.Sub(a.Builder.Theme, "assets"); err == nil {
			sources = append(sources, source{sub, http.StripPrefix("/assets/", fileserver.New(sub)), "assets/"})
		}
		if sub, err := fs.Sub(a.Builder.Theme, "public"); err == nil {
			sources = append(sources, source{sub, fileserver.New(sub), ""})
		}
	}
	// themeFile reports the source holding the file at URL path p.
	themeFile := func(p string) (http.Handler, bool) {
		name := strings.TrimPrefix(path.Clean(p), "/")
		for _, src := range sources {
			rel, ok := strings.CutPrefix(name, src.trim)
			if !ok || rel == "" {
				continue
			}
			if fi, err := fs.Stat(src.fsys, rel); err == nil && !fi.IsDir() {
				return src.h, true
			}
		}
		return nil, false
	}
	// The reload script polls an endpoint that only exists for a theme read
	// from disk.
	inject := func(html []byte) []byte { return html }
	if a.themeDir != "" {
		inject = devreload.Inject
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			dist.ServeHTTP(w, r)
			return
		}
		if h, ok := themeFile(r.URL.Path); ok {
			h.ServeHTTP(w, r)
			return
		}
		html, err := a.Builder.PreviewPath(r.Context(), r.URL.Path)
		switch {
		case errors.Is(err, build.ErrPageNotFound):
			dist.ServeHTTP(w, r)
		case err != nil:
			a.cfg.Logger.Error("dev page", "path", r.URL.Path, "err", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Robots-Tag", "noindex")
			w.Write(inject(html))
		}
	})
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if strings.HasPrefix(r.URL.Path, "/admin") {
			w.Header().Set("X-Frame-Options", "DENY")
		}
		h.ServeHTTP(w, r)
	})
}

func (a *App) serve(ctx context.Context) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{
		Addr:              a.cfg.Addr,
		Handler:           a.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute, // large uploads
		WriteTimeout:      5 * time.Minute, // builds run in the request
		IdleTimeout:       2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	n, err := a.Registry.Store.CountUsers(ctx)
	a.cfg.Logger.Info("baseplate running", "addr", a.cfg.Addr, "admin", "/admin/", "plugins", a.Registry.Plugins())
	if err != nil {
		a.cfg.Logger.Error("count users", "err", err)
	} else if n == 0 {
		a.cfg.Logger.Warn("no admin user yet – create one with: <binary> user add you@example.com")
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

func (a *App) userCmd(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	fsys := flag.NewFlagSet("user add", flag.ContinueOnError)
	name := fsys.String("name", "", "display name")
	if len(args) < 1 || args[0] != "add" {
		return errors.New("usage: user add [-name NAME] EMAIL")
	}
	if err := fsys.Parse(args[1:]); err != nil {
		return err
	}
	email := fsys.Arg(0)
	if addr, err := netmail.ParseAddress(email); err != nil || addr.Address != email {
		return fmt.Errorf("invalid e-mail address %q – usage: user add [-name NAME] EMAIL", email)
	}
	fmt.Fprint(stdout, "password (min. 10 characters): ")
	pw, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	pw = strings.TrimRight(pw, "\r\n")
	if len([]rune(pw)) < 10 {
		return errors.New("password must have at least 10 characters")
	}
	u := &storage.User{Email: email, Name: *name, PasswordHash: auth.HashPassword(pw)}
	if err := a.Registry.Store.CreateUser(ctx, u); err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	fmt.Fprintf(stdout, "\nuser %s created\n", u.Email)
	return nil
}
