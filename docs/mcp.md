# AI agents (MCP)

The `mcp` command serves the content of a site to AI agents such as Claude
Code over the [Model Context Protocol](https://modelcontextprotocol.io). The
agent starts the binary and talks to it on stdin and stdout (the stdio
transport); there is no port and no login.

Agents read entries and save **drafts** through the same validation and
hooks as the admin. They never publish or delete: what an agent writes goes
live once an editor publishes it in the admin. Only a development server
(`serve --dev`) on the same data directory shows drafts right away.

## Connect an agent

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
| `entries_save` | save a draft, new or existing; only the fields given change unless `replace` is set; `null` clears a field; with `revision`, refused if the draft was saved since |
| `entries_preview` | HTML of the saved draft rendered with the theme, as `build.Builder.Preview` |

Validation errors name the field path and the catalog key, e.g.
`body.0.html: Pflichtfeld [validation.required]`, so the agent can fix its
input. Labels and messages are in the admin language
(`BASEPLATE_ADMIN_LOCALE`).

## Good to know

| | |
|---|---|
| Access | whoever can run the binary on the data directory has full access to the content; give agents a binary only where you would give them the database |
| Authors | saves are not tied to an admin user (`entries.Event.UserID` is 0) |
| Concurrent edits | a save that changes some fields keeps what editors saved meanwhile in the others (it is merged again if the draft changed while saving). A change based on what the agent read earlier passes that `revision` and is refused if an editor saved since |
| Groups, lists, blocks | replaced as a whole by a save; items keep their `_key` to stay the same stored item |
| Preview | needs published settings with a base URL, like the preview in the admin |
| Locales | the site language only, like the admin |
| Logs | go to `Config.Logger`; stdout carries the protocol, so a custom logger must not write to it |
