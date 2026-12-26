// Package storage defines the persistence contract of baseplate.
//
// Content is stored relationally: one table per content type, component
// tables for groups, lists and blocks, and link tables for components and
// relations (see schema.go). Tables follow the schema defined in code; they
// are created and extended automatically, never dropped.
package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/i18n"
)

// ErrNotFound is returned when a requested record does not exist.
var ErrNotFound = errors.New("storage: not found")

// ErrInvalidRelation is returned when a relation points to a missing entry.
var ErrInvalidRelation = i18n.Key("validation.relationTarget")

// ReferencedError is returned by DeleteEntry while relations of other
// entries point at the entry. Referrers lists them; removing those
// relations allows the delete.
type ReferencedError struct {
	Type      string
	ID        int64
	Referrers []Referrer
}

func (e *ReferencedError) Error() string {
	return fmt.Sprintf("storage: %s #%d is referenced by %d relation(s)", e.Type, e.ID, len(e.Referrers))
}

// Dialect identifies the SQL flavour of a store. SQLite is the only one
// baseplate supports (see ARCHITECTURE.md, "Databases").
type Dialect string

const SQLite Dialect = "sqlite"

// Migration is a named schema change. SQL holds the script per dialect;
// a store runs the one of its own dialect, SQLite.
type Migration struct {
	Name string
	SQL  map[Dialect]string
}

// Version is one of the two rows an entry can have per locale: the draft
// editors work on and the published copy the site is built from.
type Version string

const (
	Draft     Version = "draft"
	Published Version = "published"
)

// Entry is one version of a content item in one locale. ID is the
// document ID, shared by all locales and versions of the item; relations
// point at it. Data holds field values: scalars, maps for groups, lists of
// maps for lists and blocks (block items carry "_type"), int64 document
// IDs for single relations and []any of them for many.
type Entry struct {
	ID      int64
	Type    string
	Slug    string
	Locale  string
	Version Version
	// PublishedAt is when the entry was last published in its locale; zero
	// if it is not published.
	PublishedAt time.Time
	// Changed is set on drafts saved since they were last published (or
	// never published).
	Changed bool
	// Revision counts the saves of a draft, from 1; a published version
	// keeps the revision of the draft it was published from. Pass a
	// draft's revision as entries.Save.Revision to detect concurrent saves.
	Revision  int64
	Data      map[string]any
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Published reports whether the entry has a published version.
func (e *Entry) Published() bool { return !e.PublishedAt.IsZero() }

// ListQuery filters ListEntries. Type and Version are required; Locale is
// matched exactly ("" is the site language). Other zero values mean "no
// filter".
type ListQuery struct {
	Type      string
	Version   Version
	Locale    string
	Published PublishedFilter
	// Slug matches the slug exactly (indexed, unlike Search).
	Slug   string
	Search string
	Limit  int
	Offset int
}

// PublishedFilter keeps entries by whether they have a published version
// in their locale; useful on drafts.
type PublishedFilter uint8

const (
	AnyPublished PublishedFilter = iota
	OnlyPublished
	OnlyUnpublished
)

// Referrer is a document whose relation field points at another one, or
// whose text field holds a searched text (TextReferrers). Field is that
// field; Nested is true when the field sits inside a component (group, list
// item or block) of the entry; Block names the block that holds the field,
// if any.
type Referrer struct {
	Type   string
	ID     int64
	Field  string
	Nested bool
	Block  string
}

// User is an admin user.
type User struct {
	ID           int64
	Email        string
	Name         string
	PasswordHash string
	CreatedAt    time.Time
}

// Session is a logged-in admin session.
type Session struct {
	Token     string
	UserID    int64
	CSRF      string
	ExpiresAt time.Time
}

// Store is everything baseplate persists, implemented by SQLStore. Consumers
// that need only part of it should depend on the smaller interfaces.
type Store interface {
	Tables
	Entries
	Users
	Sessions
	APIKeys
}

// Tables manages tables and the connection.
type Tables interface {
	Dialect() Dialect
	// DB exposes the connection, for plugins that own tables
	// (see Registry.Migration). Content goes through Entries. Inside
	// Atomic and RunOnce it is the transaction.
	DB() Querier
	// Migrate applies all migrations that have not run yet, in order.
	Migrate(ctx context.Context, ms []Migration) error
	// UseSchema creates missing tables and columns for the content schema.
	// It must be called before any entry method.
	UseSchema(ctx context.Context, s *content.Schema) error
	// RunOnce runs fn unless a run with this name was recorded before. The
	// check, fn and the record share one transaction: st is bound to it,
	// and a failed fn leaves no writes and no record. fn must use st only;
	// the store it was called on waits for the transaction. Used for data
	// migrations.
	RunOnce(ctx context.Context, name string, fn func(ctx context.Context, st Store) error) error
	Close() error
}

// Entries stores content. Plugins write through entries.Service, which
// adds validation and hooks on top. Editing happens on the draft; Publish
// copies it to the published version the site is built from.
type Entries interface {
	// SaveDraft creates or updates the draft of e.Locale. ID 0 creates a
	// new document and sets e.ID; an ID of an existing document without a
	// draft in e.Locale adds that locale. A singleton type has one document
	// for all locales: ID 0 fails once it exists, another ID is ErrNotFound.
	SaveDraft(ctx context.Context, e *Entry) error
	// Publish copies the draft to the published version, replacing it.
	Publish(ctx context.Context, typ string, id int64, locale string) error
	// Unpublish removes the published version; the draft stays.
	Unpublish(ctx context.Context, typ string, id int64, locale string) error
	GetEntry(ctx context.Context, typ string, id int64, locale string, v Version) (*Entry, error)
	GetEntryBySlug(ctx context.Context, typ, slug, locale string, v Version) (*Entry, error)
	// SingletonID returns the document of a singleton type, which holds
	// all its locales; ErrNotFound while there is none.
	SingletonID(ctx context.Context, typ string) (int64, error)
	// Locales lists the locales the document has a draft in, sorted, so
	// the site language ("") comes first; none for an unknown document.
	Locales(ctx context.Context, typ string, id int64) ([]string, error)
	// ListEntries returns one page of matching entries and the total count.
	// Reads see one snapshot: a write committed meanwhile shows up in all
	// of the result or in none of it.
	ListEntries(ctx context.Context, q ListQuery) ([]Entry, int, error)
	// DeleteEntry removes the document (all locales and versions), its
	// components and its relations. It fails with *ReferencedError while
	// other entries point at it.
	DeleteEntry(ctx context.Context, typ string, id int64) error
	// Referrers lists other documents whose relation fields (as the schema
	// declares them, in any version) point at the given document.
	Referrers(ctx context.Context, typ string, id int64) ([]Referrer, error)
	// TextReferrers lists the documents with text (e.g. a media URL)
	// anywhere in a text field, nested ones and all versions and locales
	// included. It matches plain text, not links: it ignores ASCII case,
	// also finds text inside a longer word, and misses other spellings
	// (e.g. percent-encoded). An empty text is an error.
	TextReferrers(ctx context.Context, text string) ([]Referrer, error)
	// Atomic runs fn in one write transaction on a view of the store bound
	// to it, committed if fn returns nil. Atomic calls must be serialized
	// (also across processes sharing the database): what fn reads stays
	// true until its writes are committed. entries.Service relies on this
	// for slug, URL and singleton uniqueness. fn must use only the given view.
	Atomic(ctx context.Context, fn func(Entries) error) error
}

// Users stores admin users.
type Users interface {
	CreateUser(ctx context.Context, u *User) error
	GetUser(ctx context.Context, id int64) (*User, error)
	GetUserByEmail(ctx context.Context, email string) (*User, error)
	CountUsers(ctx context.Context) (int, error)
	// SetPassword replaces the password hash of the user and deletes all
	// their sessions, in one transaction; API keys stay. ErrNotFound if
	// there is no user with id.
	SetPassword(ctx context.Context, id int64, hash string) error
	// DeleteUser removes the user, their sessions and their API keys, in
	// one transaction. ErrNotFound if there is no user with id.
	DeleteUser(ctx context.Context, id int64) error
}

// Sessions stores admin sessions.
type Sessions interface {
	CreateSession(ctx context.Context, s *Session) error
	GetSession(ctx context.Context, token string) (*Session, error)
	DeleteSession(ctx context.Context, token string) error
}

var _ Store = (*SQLStore)(nil)
