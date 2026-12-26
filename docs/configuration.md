# Configuration

`baseplate.Config` sets values in code; environment variables override them.

| Variable | Default | Description |
|---|---|---|
| `BASEPLATE_ADDR` | `:8080` | listen address |
| `BASEPLATE_DATA_DIR` | `./data` | SQLite database and uploaded media |
| `BASEPLATE_DIST_DIR` | `./dist` | static build output; a symlink is followed. The build writes `<dir>.tmp`, `<dir>.old` and `<dir>.lock` next to it, and concurrent builds (e.g. `serve` and a cron `build`) wait for each other |
| `BASEPLATE_THEME_DIR` | – | read the theme from this directory instead of `Config.Theme`; template changes apply on the next preview or build, no restart |
| `BASEPLATE_DEV` | off | same as `serve --dev`: every page renders on request at its real URL from the saved drafts (no build, no publish), with the theme read from disk, and reloads in the browser when a theme file changes. The theme comes from `BASEPLATE_THEME_DIR`, else from `./theme` if it exists. URLs without a page fall back to the last build |
| `BASEPLATE_SMTP_HOST` / `_PORT` / `_USER` / `_PASSWORD` / `_FROM` | – | outgoing mail; without a host, mails are only logged. Port 465 uses implicit TLS, other ports STARTTLS when the server offers it |
| `BASEPLATE_SECURE_COOKIES` | off | set to `1` behind HTTPS (the admin then also shows the MCP address with `https://`) |
| `BASEPLATE_BUILD_ON_PUBLISH` | off | rebuild the site in the background after published content changes (in the admin or through `Services.Entries`) |
| `BASEPLATE_ADMIN_LOCALE` | `de` | admin language (catalogs in [`i18n/locales`](../i18n/locales)) |
| `BASEPLATE_TRUSTED_PROXY_HEADER` | off | e.g. `X-Forwarded-For`; client IP for rate limits, taken from the last address in the header. Only set it behind exactly one proxy that sets or appends the header |

`Config.Store` and `Config.Mailer` replace the default SQLite store ([requirements](#custom-store)) and SMTP mailer.

The media library takes images (jpg, png, gif, webp, avif), PDFs and videos (mp4, webm). Upload limits are set in the admin under **Settings → Medien**: 20 MB for images and PDFs and 100 MB for videos unless set, at most 1024 MB each; like all settings they apply once published. An upload may take as long as its limit needs at 256 KB/s (at least 5 minutes), beyond the server's read and write timeouts. A proxy in front of baseplate needs a matching body size limit and timeout (nginx: `client_max_body_size`). Plugins saving through `Services.Media` get the default limits.

## Custom store

SQLite is the only supported database. `Config.Store` takes any `storage.Store`, e.g. to wrap the default one with logging or caching; baseplate then opens no database itself (media stays in `BASEPLATE_DATA_DIR`). `App.Close`, also called when a command ends, closes the store; if `App.Setup` fails, closing it is up to you.

| A store must | Why |
|---|---|
| serialize `Entries.Atomic` transactions, also across processes sharing the database | slug and singleton uniqueness rely on it |
| read an entry or a list page (with its count) from one snapshot, even when it takes several queries | a concurrent publish shows up entirely or not at all |

To wrap the default store, embed the `*storage.SQLStore` returned by `sqlite.Open` and override single methods:

- methods added to `storage.Store` later are promoted from the embedded store, so they do not break the build; they also bypass the wrapper until it overrides them
- overrides apply to calls on the wrapper only. `Atomic` and `RunOnce` hand out plain `SQLStore` views bound to the transaction, and `Services.Entries` saves, publishes and deletes on such a view: to intercept those calls, override `Atomic` (and `RunOnce` for data migrations) as well and wrap the view passed to the callback

## Commands

| Command | Description |
|---|---|
| `serve` | start the admin and API server, with MCP for AI agents at `/mcp` ([mcp.md](mcp.md)) |
| `build` | build the static site into the dist directory |
| `migrate` | apply database migrations (also runs on every start) |
| `user add EMAIL` | create an admin user; the password is read from stdin |
| `user passwd EMAIL` | change a user's password, read from stdin, and end all their sessions; their API keys keep working until revoked in the admin |
| `user remove EMAIL` | delete a user with all their sessions and API keys |
| `mcp` | serve the content to an AI agent over MCP on stdin/stdout; reads entries and saves drafts ([mcp.md](mcp.md)) |

## Updating

```sh
go get -u github.com/janmarkuslanger/baseplate
```

Database migrations run automatically on the next start.
