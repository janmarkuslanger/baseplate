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

Admin logins are limited in a window of 15 minutes, in memory: 10 failed attempts per client IP (per /64 for IPv6) and 100 per account from all addresses together. A successful login does not count and does not clear earlier failures.

`Config.Store` and `Config.Mailer` replace the default SQLite store ([requirements](#custom-store)) and SMTP mailer.

The media library takes images (jpg, png, gif, webp, avif), PDFs and videos (mp4, webm). Upload limits are set in the settings (fields `mediaMaxMB` and `mediaMaxVideoMB`): 20 MB for images and PDFs and 100 MB for videos unless set, at most 1024 MB each; like all settings they apply once published. An upload may take as long as its limit needs at 256 KB/s (at least 5 minutes), beyond the server's read and write timeouts. A proxy in front of baseplate needs a matching body size limit and timeout (nginx: `client_max_body_size`). Plugins saving through `Services.Media` get the default limits.

Every upload is public after the next build, also one that only a draft uses or none: the build copies the whole library to `dist/media/`, and the server serves it under `/media/` right after the upload.

Files can be deleted in the media library unless an entry uses them. The check searches the text fields of all entries (drafts and published versions, including groups, lists, blocks and rich text) for the file's URL; a file in use stays, and the admin links the entries using it. To free it, remove it from the draft and publish again (or unpublish). Limits:

- References in theme templates and in tables of plugins are not detected; check them before deleting.
- The URL is matched as text. A mention counts as a use, a percent-encoded spelling does not.
- A file picked or uploaded in an editor counts as used once the entry is saved. If it was deleted before that, the save is refused.
- The search covers all locales, but the admin edits only the site language: free a file used in another locale through `Services.Entries`.
- A save (admin, agents, `Services.Entries`) that adds a `/media/` URL of a missing file is refused: as the whole value of a text or in a link or image of rich text. A URL the saved draft already has is let through, so older entries stay editable.
- The built site keeps a deleted file until the next build.
- Files copied into `DataDir/media` by hand can only be deleted there if their name has characters other than ASCII letters, digits, `.`, `_` and `-`.

## Custom store

SQLite is the only supported database. `Config.Store` takes any `storage.Store`, e.g. to wrap the default one with logging or caching; baseplate then opens no database itself (media stays in `BASEPLATE_DATA_DIR`). `App.Close`, also called when a command ends, closes the store; if `App.Setup` fails, closing it is up to you.

| A store must | Why |
|---|---|
| serialize `Entries.Atomic` transactions, also across processes sharing the database | slug, URL and singleton uniqueness rely on it |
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
| `backup DIR` | copy the database and the media library to `DIR`; see [Backup and restore](#backup-and-restore) |
| `user add EMAIL` | create an admin user; the password is read from stdin |
| `user passwd EMAIL` | change a user's password, read from stdin, and end all their sessions; their API keys keep working until revoked in the admin |
| `user remove EMAIL` | delete a user with all their sessions and API keys |
| `mcp` | serve the content to an AI agent over MCP on stdin/stdout; reads entries and saves drafts ([mcp.md](mcp.md)) |

## Backup and restore

```sh
<binary> backup /var/backups/site-2025-01-31
```

`backup DIR` copies the database (`DIR/baseplate.db`) and the media library (`DIR/media`) of `BASEPLATE_DATA_DIR`. It may run while the server does: the database copy is one consistent state, and saves go on meanwhile. Do not copy `data/` by hand while the server runs; recent changes are in a separate file (`baseplate.db-wal`), so such a copy can be outdated or damaged.

- `DIR` must be missing or empty, and outside the media library and the dist directory, whose files are public. Use a new directory per backup; old ones are not removed.
- `backup` applies no migrations, so the new binary can also take the backup before an update.
- If `backup` fails, it exits with an error and removes what it wrote. If it is killed, `DIR` holds a `baseplate.db.partial` instead of `baseplate.db`: delete it.
- The copy holds password hashes and form submissions. The database copy is readable only by the user running the command; keep it that way when moving it elsewhere.
- Not included: `dist/` (run `build`), the theme and the environment variables.
- With `Config.Store` set, `backup` refuses; use the tools of that database.

`DIR` is a complete data directory. To restore, stop the server, move the current data directory away and put a copy of the backup in its place, owned by the user the server runs as:

```sh
mv data data.old
cp -Rp /var/backups/site-2025-01-31 data
```

Then start the server and run `build`. To check a backup without touching the site, start a second server on it, on a copy because the start applies migrations:

```sh
cp -Rp /var/backups/site-2025-01-31 /tmp/check
BASEPLATE_DATA_DIR=/tmp/check BASEPLATE_DIST_DIR=/tmp/check-dist BASEPLATE_ADDR=127.0.0.1:8081 <binary> serve
```

## Updating

```sh
go get -u github.com/janmarkuslanger/baseplate
```

Database migrations run automatically on the next start. Take a [backup](#backup-and-restore) first: an older binary may not work with a migrated database.
