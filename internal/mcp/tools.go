package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/janmarkuslanger/baseplate/build"
	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/entries"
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

// schema_describe

type typeInfo struct {
	Name        string      `json:"name"`
	Label       string      `json:"label"`
	LabelPlural string      `json:"labelPlural,omitempty"`
	Singleton   bool        `json:"singleton,omitempty"`
	Routable    bool        `json:"routable,omitempty"`
	Hidden      bool        `json:"hidden,omitempty"`
	Path        string      `json:"path,omitempty"`
	TitleField  string      `json:"titleField"`
	Fields      []fieldInfo `json:"fields"`
}

type blockInfo struct {
	Name       string      `json:"name"`
	Label      string      `json:"label"`
	Restricted bool        `json:"restricted,omitempty"`
	Fields     []fieldInfo `json:"fields"`
}

type fieldInfo struct {
	Name      string       `json:"name"`
	Label     string       `json:"label,omitempty"`
	Kind      string       `json:"kind"`
	Value     string       `json:"value"`
	Help      string       `json:"help,omitempty"`
	Required  bool         `json:"required,omitempty"`
	MaxLength int          `json:"maxLength,omitempty"`
	Options   []optionInfo `json:"options,omitempty"`
	Ref       string       `json:"ref,omitempty"`
	Many      bool         `json:"many,omitempty"`
	Inverse   string       `json:"inverse,omitempty"`
	Blocks    []string     `json:"blocks,omitempty"`
	Fields    []fieldInfo  `json:"fields,omitempty"`
}

type optionInfo struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

func (c *tools) describe(_ context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Type string `json:"type"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	types := c.reg.Schema.Types()
	if a.Type != "" {
		t, err := c.contentType(a.Type)
		if err != nil {
			return nil, err
		}
		types = []*content.Type{t}
	}
	out := struct {
		Types  []typeInfo  `json:"types"`
		Blocks []blockInfo `json:"blocks"`
	}{Types: []typeInfo{}, Blocks: []blockInfo{}}
	for _, t := range types {
		ti := typeInfo{
			Name: t.Name, Label: c.t(t.Label), LabelPlural: c.t(t.LabelPlural), Singleton: t.Singleton,
			Routable: t.Routable, Hidden: t.Hidden, TitleField: t.Title(), Fields: c.fields(t.Fields),
		}
		if t.Routable {
			ti.Path = t.PathPattern()
		}
		out.Types = append(out.Types, ti)
	}
	for _, b := range c.reg.Schema.AllBlocks() {
		out.Blocks = append(out.Blocks, blockInfo{Name: b.Name, Label: c.t(b.Label), Restricted: b.Restricted, Fields: c.fields(b.Fields)})
	}
	return out, nil
}

func (c *tools) fields(fs []content.Field) []fieldInfo {
	out := make([]fieldInfo, len(fs))
	for i, f := range fs {
		k, _ := c.reg.Schema.Kind(f.Kind)
		fi := fieldInfo{
			Name: f.Name, Label: c.t(f.Label), Kind: f.Kind, Value: valueType(k.Storage, f.Many), Help: c.t(f.Help),
			Required: f.Required, MaxLength: f.Max, Ref: f.Ref, Many: f.Many, Inverse: f.Inverse, Fields: c.fields(f.Fields),
		}
		for _, o := range f.Options {
			fi.Options = append(fi.Options, optionInfo{Value: o.Value, Label: c.t(o.Label)})
		}
		if k.Storage == content.StoreBlocks {
			for _, b := range c.reg.Schema.Blocks(f) {
				fi.Blocks = append(fi.Blocks, b.Name)
			}
		}
		out[i] = fi
	}
	return out
}

// valueType is the JSON type of a field's value.
func valueType(s content.Storage, many bool) string {
	switch s {
	case content.StoreNumber:
		return "number"
	case content.StoreBool:
		return "boolean"
	case content.StoreGroup:
		return "object"
	case content.StoreList, content.StoreBlocks:
		return "array"
	case content.StoreRelation:
		if many {
			return "array"
		}
		return "integer"
	}
	return "string"
}

// entries_list and entries_get

type summary struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Slug      string `json:"slug,omitempty"`
	URL       string `json:"url,omitempty"`
	Published bool   `json:"published"`
	// UnpublishedChanges is set when the draft was saved since it was last
	// published, or was never published.
	UnpublishedChanges bool       `json:"unpublishedChanges"`
	PublishedAt        *time.Time `json:"publishedAt,omitempty"`
	UpdatedAt          time.Time  `json:"updatedAt"`
}

type entryInfo struct {
	Type string `json:"type"`
	summary
	Version storage.Version `json:"version"`
	// Revision counts the draft's saves; see entries_save.
	Revision  int64          `json:"revision"`
	CreatedAt time.Time      `json:"createdAt"`
	AdminPath string         `json:"adminPath"`
	Data      map[string]any `json:"data"`
	Note      string         `json:"note,omitempty"`
}

func (c *tools) list(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		Search string `json:"search"`
		Slug   string `json:"slug"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	t, err := c.contentType(a.Type)
	if err != nil {
		return nil, err
	}
	q := storage.ListQuery{Type: t.Name, Version: storage.Draft, Search: a.Search, Slug: a.Slug, Limit: min(max(a.Limit, 0), 200), Offset: max(a.Offset, 0)}
	if q.Limit == 0 {
		q.Limit = 50
	}
	switch a.Status {
	case "", "any":
	case "published":
		q.Published = storage.OnlyPublished
	case "unpublished":
		q.Published = storage.OnlyUnpublished
	default:
		return nil, fmt.Errorf("invalid status %q: any, published or unpublished", a.Status)
	}
	list, total, err := c.reg.Store.ListEntries(ctx, q)
	if err != nil {
		return nil, err
	}
	parent := c.publishedParent(ctx, t.Name)
	out := make([]summary, len(list))
	for i := range list {
		out[i] = c.summary(t, &list[i], parent)
	}
	return map[string]any{"total": total, "offset": q.Offset, "entries": out}, nil
}

func (c *tools) get(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Type    string `json:"type"`
		ID      int64  `json:"id"`
		Version string `json:"version"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	t, err := c.contentType(a.Type)
	if err != nil {
		return nil, err
	}
	v := storage.Draft
	switch a.Version {
	case "", "draft":
	case "published":
		v = storage.Published
	default:
		return nil, fmt.Errorf("invalid version %q: draft or published", a.Version)
	}
	e, err := c.load(ctx, t, a.ID, v)
	if err != nil {
		return nil, err
	}
	return c.entryInfo(ctx, t, e), nil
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

// publishedParent looks up parents like the build does: published only.
func (c *tools) publishedParent(ctx context.Context, typ string) func(int64) *storage.Entry {
	return func(id int64) *storage.Entry {
		e, err := c.reg.Store.GetEntry(ctx, typ, id, "", storage.Published)
		if err != nil {
			return nil
		}
		return e
	}
}

func (c *tools) summary(t *content.Type, e *storage.Entry, parent func(int64) *storage.Entry) summary {
	s := summary{ID: e.ID, Published: e.Published(), UnpublishedChanges: e.Changed, UpdatedAt: e.UpdatedAt.UTC()}
	if v := e.Data[t.Title()]; v != nil {
		s.Title = fmt.Sprint(v)
	}
	if e.Published() {
		at := e.PublishedAt.UTC()
		s.PublishedAt = &at
	}
	if t.Routable {
		s.Slug = e.Slug
		// The only error is a parent cycle; the entry then shows no URL.
		s.URL, _ = build.EntryURL(t, e, parent)
	}
	return s
}

func (c *tools) entryInfo(ctx context.Context, t *content.Type, e *storage.Entry) entryInfo {
	info := entryInfo{
		Type: t.Name, summary: c.summary(t, e, c.publishedParent(ctx, t.Name)), Version: e.Version, Revision: e.Revision,
		CreatedAt: e.CreatedAt.UTC(), AdminPath: fmt.Sprintf("/admin/c/%s/%d", t.Name, e.ID), Data: e.Data,
	}
	if t.Singleton {
		info.AdminPath = "/admin/c/" + t.Name
	}
	if info.Data == nil {
		info.Data = map[string]any{}
	}
	return info
}

// entries_save

func (c *tools) save(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Type     string         `json:"type"`
		ID       int64          `json:"id"`
		Data     map[string]any `json:"data"`
		Replace  bool           `json:"replace"`
		Revision *int64         `json:"revision"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	t, err := c.contentType(a.Type)
	if err != nil {
		return nil, err
	}
	if a.Data == nil {
		return nil, errors.New("data is required: an object of field values")
	}
	if a.ID < 0 {
		return nil, errNegativeID // entries.Service would create an entry
	}
	if t.Singleton && a.ID == 0 && a.Revision != nil && *a.Revision != 0 {
		// A revision counts the saves of one document; without its id it
		// could match a singleton created anew since.
		return nil, errors.New("revision needs the id of the entry it was read from (from entries_get)")
	}
	in := entries.Save{Type: t.Name, ID: a.ID, Data: a.Data, UserID: callerOf(ctx).UserID}
	if a.Revision != nil {
		in.Revision, in.CheckRevision = *a.Revision, true
	}
	var res *entries.Result
	for attempt := 1; ; attempt++ {
		if !a.Replace {
			// Merge into the latest draft and bind the save to the revision
			// read, so a save in between is not overwritten: the service
			// refuses, and the merge is repeated on the newer draft.
			data, id, rev, err := c.draftData(ctx, t, a.ID)
			if err != nil {
				return nil, err
			}
			maps.Copy(data, a.Data)
			// Save to the document read (a singleton resolved by type), so
			// the merge cannot land on another one.
			in.ID, in.Data = id, data
			if a.Revision == nil {
				in.Revision, in.CheckRevision = rev, true
			}
		}
		res, err = c.reg.Entries.Save(ctx, in)
		if !errors.Is(err, entries.ErrConflict) || a.Replace || a.Revision != nil || attempt == mergeAttempts {
			break
		}
	}
	if errors.Is(err, entries.ErrConflict) {
		if a.Revision != nil {
			return nil, fmt.Errorf("not saved: the draft is no longer at revision %d, it was saved in the meantime; "+
				"read it again with entries_get and apply your change to the current version", *a.Revision)
		}
		return nil, errors.New("not saved: the draft kept changing while saving; try again")
	}
	if errors.Is(err, entries.ErrNotFound) {
		return nil, fmt.Errorf("no %s with id %d", t.Name, a.ID)
	}
	if errs, ok := errors.AsType[content.Errors](err); ok {
		return nil, c.invalid(errs)
	}
	if err != nil {
		return nil, c.tr(err)
	}
	info := c.entryInfo(ctx, t, res.Entry)
	info.Note = "Saved as draft. The built site is unchanged until an editor publishes the entry in the admin; " +
		"only a development server (serve --dev) shows drafts right away."
	return info, nil
}

// mergeAttempts bounds how often a partial save is merged again after a
// concurrent save of the same draft.
const mergeAttempts = 3

// draftData returns the field values, the document id and the revision of
// the draft that a save with id changes, the values in the shape the admin
// sends them: decoded JSON. A singleton is resolved by its type. A new
// entry, and a singleton not saved yet, start empty at id and revision 0.
func (c *tools) draftData(ctx context.Context, t *content.Type, id int64) (map[string]any, int64, int64, error) {
	data := map[string]any{}
	if id == 0 && !t.Singleton {
		return data, 0, 0, nil
	}
	if id == 0 {
		if _, err := c.reg.Store.SingletonID(ctx, t.Name); errors.Is(err, storage.ErrNotFound) {
			return data, 0, 0, nil
		}
	}
	e, err := c.load(ctx, t, id, storage.Draft)
	if err != nil {
		return nil, 0, 0, err
	}
	b, err := json.Marshal(e.Data)
	if err != nil {
		return nil, 0, 0, err
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return nil, 0, 0, err
	}
	if data == nil {
		data = map[string]any{}
	}
	return data, e.ID, e.Revision, nil
}

// invalid lists validation errors by field path, with the catalog key so
// the agent can tell them apart in any admin language.
func (c *tools) invalid(errs content.Errors) error {
	var b strings.Builder
	b.WriteString("not saved, invalid values:")
	for _, path := range slices.Sorted(maps.Keys(errs)) {
		name := path
		if path == "_" {
			name = "entry"
		}
		fmt.Fprintf(&b, "\n- %s: %s", name, c.i18n.Tr(c.lang, errs[path]))
		if code := errorCode(errs[path]); code != "" {
			fmt.Fprintf(&b, " [%s]", code)
		}
	}
	return errors.New(b.String())
}

// entries_preview

func (c *tools) preview(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Type string `json:"type"`
		ID   int64  `json:"id"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	t, err := c.contentType(a.Type)
	if err != nil {
		return nil, err
	}
	if !t.Routable {
		return nil, fmt.Errorf("%s has no pages: only routable types can be previewed", t.Name)
	}
	e, err := c.load(ctx, t, a.ID, storage.Draft)
	if err != nil {
		return nil, err
	}
	html, err := c.builder.Preview(ctx, e)
	if err != nil {
		return nil, c.tr(err)
	}
	return string(html), nil
}
