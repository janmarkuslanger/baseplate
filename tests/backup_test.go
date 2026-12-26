package tests

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate"
	"github.com/janmarkuslanger/baseplate/storage"
	"github.com/janmarkuslanger/baseplate/storage/sqlite"
)

// runBackup runs `backup args...` for the site in dataDir.
func runBackup(dataDir string, args ...string) error {
	app := baseplate.New(baseplate.Config{DataDir: dataDir, DistDir: filepath.Join(filepath.Dir(dataDir), "dist"), Theme: testTheme, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	return app.Run(context.Background(), append([]string{"backup"}, args...), strings.NewReader(""), io.Discard)
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// names lists the entries of dir.
func names(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return strings.Join(out, " ")
}

// A backup taken while the server runs works as a data directory.
func TestBackupWhileServing(t *testing.T) {
	_, dist, c := startApp(t, io.Discard)
	c.login()
	if res, body := c.save("page", "published", map[string]any{"title": "Saved page", "slug": "saved"}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", res.StatusCode, body)
	}
	data := filepath.Join(filepath.Dir(dist), "data")
	write(t, filepath.Join(data, "media", "a.png"), "image")
	write(t, filepath.Join(data, "media", ".upload-1"), "half an im")

	dir := filepath.Join(data, "backups", "it's one") // inside the data directory, missing parents
	if err := runBackup(data, dir); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); got != "baseplate.db media" {
		t.Errorf("backup holds %q", got)
	}
	if got := names(t, filepath.Join(dir, "media")); got != "a.png" {
		t.Errorf("media holds %q", got)
	}
	if info, err := os.Stat(filepath.Join(dir, "baseplate.db")); err != nil {
		t.Error(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("database mode = %v", info.Mode())
	}

	restored := baseplate.New(baseplate.Config{DataDir: dir, DistDir: filepath.Join(t.TempDir(), "dist"), Theme: testTheme,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err := restored.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if n, err := restored.Registry.Store.CountUsers(context.Background()); err != nil || n != 1 {
		t.Errorf("users = %d, %v", n, err)
	}
	pages, _, err := restored.Registry.Store.ListEntries(context.Background(), storage.ListQuery{Type: "page", Version: storage.Published})
	if err != nil || len(pages) != 1 || pages[0].Data["title"] != "Saved page" {
		t.Errorf("pages = %+v, %v", pages, err)
	}
}

// The backup before an update holds the old state: no migration runs, in the
// source or in the copy.
func TestBackupDoesNotMigrate(t *testing.T) {
	data, dir := t.TempDir(), t.TempDir() // an existing empty directory is fine
	tables := func(path string, setup string) (n int) {
		st, err := sqlite.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if _, err := st.DB().ExecContext(context.Background(), setup); err != nil {
			t.Fatal(err)
		}
		if err := st.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM sqlite_master`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	tables(filepath.Join(data, "baseplate.db"), `CREATE TABLE old (id INTEGER PRIMARY KEY)`)
	if err := runBackup(data, dir); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{data, dir} {
		if n := tables(filepath.Join(d, "baseplate.db"), `SELECT id FROM old`); n != 1 {
			t.Errorf("%s holds %d tables, want only the old one", d, n)
		}
	}
	if got := names(t, dir); got != "baseplate.db" {
		t.Errorf("backup without media holds %q", got)
	}
}

func TestBackupErrors(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// No database: nothing is created, neither source nor target.
	if err := runBackup(data, filepath.Join(root, "out")); err == nil || !strings.Contains(err.Error(), "database") {
		t.Errorf("missing database: %v", err)
	}
	if got := names(t, root); got != "" {
		t.Errorf("failed backup created %q", got)
	}

	if err := os.Mkdir(data, 0o755); err != nil {
		t.Fatal(err)
	}
	src, err := sqlite.Open(filepath.Join(data, "baseplate.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	write(t, filepath.Join(root, "full", "file"), "keep")
	write(t, filepath.Join(root, "file"), "keep")
	out := filepath.Join(root, "out")
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"no argument", "usage", nil},
		{"empty argument", "usage", []string{""}},
		{"surplus argument", "usage", []string{out, "x"}},
		{"unknown flag", "flag", []string{"-x"}},
		{"not empty", "not empty", []string{filepath.Join(root, "full")}},
		{"data directory", "not empty", []string{data}},
		{"file", "file", []string{filepath.Join(root, "file")}},
		{"missing media library", "public", []string{filepath.Join(data, "media", "b")}},
		{"dist directory", "public", []string{filepath.Join(root, "dist", "b")}},
	} {
		if err := runBackup(data, tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v, want %q", tc.name, err, tc.want)
		}
	}

	custom := baseplate.New(baseplate.Config{DataDir: data, Store: st})
	if err := custom.Run(context.Background(), []string{"backup", out}, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "Config.Store") {
		t.Errorf("custom store: %v", err)
	}
	if got := names(t, root); got != "data file full" {
		t.Errorf("after refused backups: %q", got)
	}
}

// The files of the media library are public, so a backup never goes there,
// not even through a symlink.
func TestBackupInsideMedia(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	media := filepath.Join(data, "media")
	write(t, filepath.Join(media, "a.png"), "image")
	st, err := sqlite.Open(filepath.Join(data, "baseplate.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dirs := []string{filepath.Join(media, "x", "y")}
	link := filepath.Join(root, "link")
	if err := os.Symlink(media, link); err == nil {
		dirs = append(dirs, filepath.Join(link, "x"))
	}
	for _, dir := range dirs {
		if err := runBackup(data, dir); err == nil || !strings.Contains(err.Error(), "public") {
			t.Errorf("%s: %v", dir, err)
		}
	}
	if got := names(t, media); got != "a.png" {
		t.Errorf("media holds %q", got)
	}
}

// Where file names ignore case, "Media" becomes the missing library once it
// is created.
func TestBackupOverMissingMedia(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	write(t, filepath.Join(data, "probe"), "")
	if _, err := os.Stat(filepath.Join(data, "PROBE")); err != nil {
		t.Skip("case-sensitive file system")
	}
	st, err := sqlite.Open(filepath.Join(data, "baseplate.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := runBackup(data, filepath.Join(data, "Media")); err == nil || !strings.Contains(err.Error(), "public") {
		t.Errorf("error %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "media")); !os.IsNotExist(err) {
		t.Errorf("target left behind: %v", err)
	}
}

// If the media library cannot be copied, nothing is left that looks like a
// backup.
func TestBackupFailsOnMedia(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	write(t, filepath.Join(data, "media", "a.png"), "image")
	// A symlink to a directory cannot be copied as a file.
	if err := os.Symlink(root, filepath.Join(data, "media", "z.png")); err != nil {
		t.Skip("symlinks:", err)
	}
	st, err := sqlite.Open(filepath.Join(data, "baseplate.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := runBackup(data, filepath.Join(root, "new")); err == nil {
		t.Error("no error")
	}
	empty := filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runBackup(data, empty); err == nil {
		t.Error("no error")
	}
	if got := names(t, root) + "|" + names(t, empty); got != "data empty|" {
		t.Errorf("left behind: %q", got)
	}
}
