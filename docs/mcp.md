# AI agents (MCP)

baseplate serves the content of a site to AI agents such as Claude over the
[Model Context Protocol](https://modelcontextprotocol.io), in two ways:

| | For | Login |
|---|---|---|
| HTTPS at `/mcp` of `serve` | Claude on claude.ai, in the desktop and mobile apps (a connector), Claude Code, any MCP client on any machine | an API key from the admin |
| the `mcp` command (stdio) | an agent on the machine with the binary and the data directory, e.g. Claude Code in the customer project | none: whoever runs the binary |

Agents read entries and save **drafts** through the same validation and
hooks as the admin. They never publish or delete: what an agent writes goes
live once an editor publishes it in the admin. Only a development server
(`serve --dev`) on the same data directory shows drafts right away.

## Connect over HTTPS

1. In the admin, open the page for agent access and create a key. It is shown once;
   copy it. The page also shows the address to connect to,
   `https://<host>/mcp`.
2. Add it to the agent:
   - **Claude** (claude.ai, desktop, mobile): Settings → Connectors → add a
     custom connector with the address as URL and the key as API key
     (`Authorization: Bearer`). On Team and Enterprise plans an owner adds
     it.
   - **Claude Code**:

     ```sh
     claude mcp add --transport http baseplate https://acme.example/mcp --header "Authorization: Bearer bpk_…"
     ```

Claude connects to connectors from Anthropic's cloud, not from the user's
computer, so `/mcp` must be reachable from the internet over HTTPS (port
443), which it is wherever the admin is. Behind a proxy, set
`BASEPLATE_SECURE_COOKIES=1` so the admin shows the address with `https://`.

| Key | |
|---|---|
| Scopes | `write` (read and save drafts) or `read` (read only); a read key does not list or run `entries_save`. No key publishes or deletes |
| Author | a key acts for the admin who created it: saves carry that user (`entries.Event.UserID`), like saves in the admin |
| Revoke | in the admin, on the page the key was created on; the key stops working with the next request |
| Storage | only a SHA-256 hash of the key is stored; the admin shows its first characters and when it was last used |
| Header | `Authorization: Bearer <key>`, or the key alone in `Authorization` |

The endpoint speaks the Streamable HTTP transport: the client POSTs a
JSON-RPC message and receives the answer as JSON. There are no sessions and
no event stream (`GET` answers 405). The first check is the `Origin` header,
MCP's protection against DNS rebinding: a request from a browser page of
another origin gets 403. Agents send none. Next comes the key: a request
without a valid one gets 401, before anything else is checked.

## Connect over stdio

The agent runs the binary with the same data directory as `serve`. Both can
run at the same time.

Claude Code, in the customer project:

```sh
claude mcp add baseplate -- go run . mcp
```

With a built binary on a server, or over SSH:

```sh
claude mcp add baseplate -- env BASEPLATE_DATA_DIR=/srv/acme/data /srv/acme/acme-site mcp
claude mcp add baseplate -- ssh editor@acme.example "cd /srv/acme && ./acme-site mcp"
```

Other clients (Claude Desktop, a project's `.mcp.json`) take the same command
in their configuration:

```json
{
  "mcpServers": {
    "baseplate": {
      "command": "/srv/acme/acme-site",
      "args": ["mcp"],
      "env": { "BASEPLATE_DATA_DIR": "/srv/acme/data" }
    }
  }
}
```

## Tools

| Tool | Does |
|---|---|
| `schema_describe` | content types, their fields (kind, JSON value type, required, options, relation target, nested fields) and blocks |
| `entries_list` | entries of a type: id, title, slug, URL, published, unpublished changes; filter by status, search, slug; paged |
| `entries_get` | one entry with its field values and revision, draft (default) or published; singletons without id |
| `entries_save` | save a draft, new or existing; only the fields given change unless `replace` is set; `null` clears a field; with `revision`, refused if the draft was saved since; give the entry's `id` with it, also for singletons, except `revision` 0, which asks that no draft exists yet |
| `entries_preview` | HTML of the saved draft rendered with the theme, as `build.Builder.Preview` |

Validation errors name the field path and the catalog key, e.g.
`body.0.html: Pflichtfeld [validation.required]`, so the agent can fix its
input. Labels and messages are in the admin language
(`BASEPLATE_ADMIN_LOCALE`).

A storage error while reading the parents that make up an entry's URL is
reported instead of returning a wrong URL. If it happens after
`entries_save` stored the draft, the error says so and names the id and
revision: read the entry again instead of repeating the save.

## Good to know

| | |
|---|---|
| Several sites | the server instructions start with the site name and base URL from the published settings, so an agent connected to several sites uses the one the user names. Clients read them when they connect: reconnect after changing the settings |
| Access | over HTTPS, an API key and its scope; over stdio, whoever can run the binary on the data directory has full access to the content: give agents a binary only where you would give them the database |
| Authors | over HTTPS, saves carry the user of the key; over stdio, no user (`entries.Event.UserID` is 0) |
| Concurrent edits | a save that changes some fields keeps what editors saved meanwhile in the others (it is merged again if the draft changed while saving). A change based on what the agent read earlier passes that `revision` and is refused if an editor saved since. The other way round, an editor who has the entry open while the agent saves is told so on saving, and overwrites the agent's draft only by saving again |
| Groups, lists, blocks | replaced as a whole by a save; items keep their `_key` to stay the same stored item |
| Preview | needs published settings with a base URL, like the preview in the admin |
| Locales | the site language only, like the admin |
| Path | `/mcp` belongs to `serve`: plugin routes must not use it, and a page with the slug `mcp` is reachable at `/mcp/` only |
| Logs | go to `Config.Logger`; over stdio, stdout carries the protocol, so a custom logger must not write to it |
