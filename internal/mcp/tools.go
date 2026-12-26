package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"

	"github.com/janmarkuslanger/baseplate/build"
	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/i18n"
	"github.com/janmarkuslanger/baseplate/plugin"
	"github.com/janmarkuslanger/baseplate/settings"
	"github.com/janmarkuslanger/baseplate/storage"
)

const instructions = `baseplate is a CMS that builds a static website. Its content is a set of entries of content types; schema_describe lists the types, their fields and the blocks.

Every entry has a draft and, once an editor publishes it, a published version. The website is built from the published versions only; only a development server started with "serve --dev" renders the drafts. These tools read entries and save drafts; they never publish or delete. After saving, tell the user what changed and that it goes live once they publish it in the admin (the entry's adminPath).

Editors may change the same drafts while you work. entries_get returns the draft's id and revision: pass both to entries_save when your change depends on what you read, so the save is refused instead of overwriting a newer edit. Then read the entry again and redo the change.

Typical flow: schema_describe, then entries_list and entries_get to find and read entries, entries_save to change a draft, entries_preview to check the page. Without entries_save, the connection may only read.

Field values in data, by kind:
- text, textarea, email, url, timezone: string
- slug: lowercase letters and digits, words joined by "-"
- select: one of the field's option values
- richtext: HTML; it is sanitized on save
- image: a "/media/…" path from the media library or an http(s) URL
- number: number; bool: true or false
- date, datetime: Unix seconds or an RFC 3339 string with offset
- relation: the id of an entry of the field's "ref" type; an array of ids if "many"
- group: an object of its fields; list: an array of such objects
- blocks: an array of objects, each with "_type" (one of the field's blocks) and that block's fields
- other kinds (from plugins): the field's "value" type
Items of groups, lists and blocks carry a "_key"; keep it on the items you keep and leave it out on new ones.`

// instructions are the server instructions, led by the website this
// server manages as its published settings name it, so an agent connected
// to several sites picks the one the user means.
func (c *tools) instructions(ctx context.Context) (string, error) {
	cfg, err := settings.Load(ctx, c.reg.Store)
	if err != nil {
		return "", fmt.Errorf("load settings: %w", err)
	}
	if cfg.BaseURL == "" {
		return instructions, nil
	}
	site := "the website at " + cfg.BaseURL
	if cfg.SiteName != "" {
		site = fmt.Sprintf("the website %q at %s", cfg.SiteName, cfg.BaseURL)
	}
	return "This server manages " + site + ". Use it when the user refers to this website, its name or its domain; other servers may manage other websites.\n\n" + instructions, nil
}

const modulePath = "github.com/janmarkuslanger/baseplate"

// New returns a server with the content tools of reg. lang is the language
// of labels and error messages (the admin locale; default i18n.Default).
func New(reg *plugin.Registry, b *build.Builder, lang string, logger *slog.Logger) *Server {
	if lang == "" {
		lang = i18n.Default
	}
	c := &tools{reg: reg, builder: b, lang: lang, i18n: i18n.NewBundle(append(i18n.Core(), i18n.Catalogs.Items(reg)...)...)}
	return &Server{
		Name:         "baseplate",
		Version:      version(),
		Instructions: c.instructions,
		Logger:       logger,
		Tools: []Tool{
			{
				Name:  "schema_describe",
				Title: "Describe the content model",
				Description: "Lists the content types with their fields (name, kind, JSON value type, required, options, relation target, nested fields) " +
					"and the blocks that blocks fields accept. Call it first: entries_save takes field values by these names and kinds.",
				InputSchema: object(nil, map[string]any{
					"type": prop("string", "Only this content type; omit for all."),
				}),
				ReadOnly: true,
				Call:     c.describe,
			},
			{
				Name:  "entries_list",
				Title: "List entries",
				Description: "Lists the entries of a content type, newest first: id, title, slug, URL, whether it is published and whether the draft " +
					"has changes that are not published yet. Use entries_get for the field values.",
				InputSchema: object([]string{"type"}, map[string]any{
					"type":   prop("string", "Content type name (see schema_describe)."),
					"status": enum("published: has a published version; unpublished: has none. Default: any.", "any", "published", "unpublished"),
					"search": prop("string", "Substring to find in the slug and the text fields."),
					"slug":   prop("string", "Exact slug."),
					"limit":  prop("integer", "Entries per page, 1 to 200. Default 50."),
					"offset": prop("integer", "Entries to skip, for the next page."),
				}),
				ReadOnly: true,
				Call:     c.list,
			},
			{
				Name:        "entries_get",
				Title:       "Read an entry",
				Description: "Returns one entry with all its field values (data), by default its draft.",
				InputSchema: object([]string{"type"}, map[string]any{
					"type":    prop("string", "Content type name."),
					"id":      prop("integer", "Entry id; omit for singleton types such as the settings."),
					"version": enum("draft (default): what editors work on; published: what the site shows.", "draft", "published"),
				}),
				ReadOnly: true,
				Call:     c.get,
			},
			{
				Name:  "entries_save",
				Title: "Save a draft",
				Description: "Saves the draft of an entry with the same validation and hooks as the admin; it never publishes. Without id it creates an entry " +
					"(singleton types: saves their one entry). By default only the fields in data change and the others keep their draft values; " +
					"null clears a field. Groups, lists and blocks are replaced as a whole, so send their full value. With replace, data becomes the " +
					"whole draft. With revision, the save is refused if someone saved the draft since that revision. Invalid values are reported " +
					"by field path (e.g. body.2.text) and nothing is saved.",
				InputSchema: object([]string{"type", "data"}, map[string]any{
					"type":    prop("string", "Content type name."),
					"id":      prop("integer", "Entry id; omit to create an entry, and for singleton types."),
					"data":    prop("object", "Field values by field name (see schema_describe and the server instructions)."),
					"replace": prop("boolean", "Replace the whole draft with data instead of changing only the given fields."),
					"revision": prop("integer", "Revision of the draft your change is based on (from entries_get or an earlier save); the save is refused if the draft was saved since. "+
						"Give it with the entry's id, also for singletons; 0 asks that no draft exists yet and needs no id."),
				}),
				Call: c.save,
			},
			{
				Name:  "entries_preview",
				Title: "Preview a page",
				Description: "Renders the saved draft of an entry of a routable type with the site's theme, as its page will look once published " +
					"(other entries appear in their published versions). Returns the HTML; nothing is written to the site.",
				InputSchema: object([]string{"type", "id"}, map[string]any{
					"type": prop("string", "Content type name; the type must be routable."),
					"id":   prop("integer", "Entry id."),
				}),
				ReadOnly: true,
				Call:     c.preview,
			},
		},
	}
}

// version is the baseplate version compiled into the binary.
func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "devel"
	}
	if info.Main.Path == modulePath {
		return info.Main.Version
	}
	for _, d := range info.Deps {
		if d.Path == modulePath {
			return d.Version
		}
	}
	return "devel"
}

func object(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func prop(typ, desc string) map[string]any {
	return map[string]any{"type": typ, "description": desc}
}

func enum(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}

type tools struct {
	reg     *plugin.Registry
	builder *build.Builder
	lang    string
	i18n    *i18n.Bundle
}

// decode reads tool arguments; unknown names are an error, so the agent
// learns about typos.
func decode(args json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

func (c *tools) t(key string) string {
	if key == "" {
		return ""
	}
	return c.i18n.T(c.lang, key)
}

// tr translates an error that carries a catalog key.
func (c *tools) tr(err error) error {
	if errorCode(err) == "" {
		return err
	}
	return errors.New(c.i18n.Tr(c.lang, err))
}

// errorCode is the catalog key of an error, if it has one.
func errorCode(err error) string {
	if m, ok := errors.AsType[i18n.Msg](err); ok {
		return m.Key
	}
	if k, ok := errors.AsType[i18n.Key](err); ok {
		return string(k)
	}
	return ""
}

func (c *tools) contentType(name string) (*content.Type, error) {
	if name == "" {
		return nil, errors.New("type is required (see schema_describe)")
	}
	t, ok := c.reg.Schema.Type(name)
	if !ok {
		var names []string
		for _, t := range c.reg.Schema.Types() {
			names = append(names, t.Name)
		}
		return nil, fmt.Errorf("unknown content type %q; types: %s", name, strings.Join(names, ", "))
	}
	return t, nil
}

var errNegativeID = errors.New("id must be a positive number; omit it to create an entry or for singleton types")

// load reads one version of an entry; id 0 is the one entry of a
// singleton type.
func (c *tools) load(ctx context.Context, t *content.Type, id int64, v storage.Version) (*storage.Entry, error) {
	if id < 0 {
		return nil, errNegativeID
	}
	if id == 0 {
		if !t.Singleton {
			return nil, fmt.Errorf("id is required: %s is not a singleton type", t.Name)
		}
		sid, err := c.reg.Store.SingletonID(ctx, t.Name)
		if errors.Is(err, storage.ErrNotFound) {
			return nil, fmt.Errorf("%s has not been saved yet", t.Name)
		}
		if err != nil {
			return nil, err
		}
		id = sid
	}
	e, err := c.reg.Store.GetEntry(ctx, t.Name, id, "", v)
	if errors.Is(err, storage.ErrNotFound) || (err == nil && e.Type != t.Name) {
		if v == storage.Published {
			return nil, fmt.Errorf("%s %d has no published version", t.Name, id)
		}
		return nil, fmt.Errorf("no %s with id %d", t.Name, id)
	}
	return e, err
}
