package media

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCopyTo(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, name := range []string{"old.png", "sub/new.png", tempPrefix + "42"} {
		p := filepath.Join(s.Dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(filepath.Join(s.Dir, "old.png"), old, old); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "media")
	if err := s.CopyTo(dst); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"old.png", "sub/new.png"} {
		if b, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(b) != name {
			t.Errorf("%s = %q, %v", name, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, tempPrefix+"42")); !os.IsNotExist(err) {
		t.Errorf("in-progress upload copied: %v", err)
	}
	src, err := os.Stat(filepath.Join(s.Dir, "old.png"))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dst, "old.png"))
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) || info.Mode() != src.Mode() {
		t.Errorf("copy has time %v and mode %v, want %v and %v", info.ModTime(), info.Mode(), old, src.Mode())
	}
	// Existing files are never overwritten.
	if err := s.CopyTo(dst); !os.IsExist(err) {
		t.Errorf("second copy: %v", err)
	}
	if err := (Store{Dir: filepath.Join(s.Dir, "missing")}).CopyTo(filepath.Join(dst, "x")); err != nil {
		t.Errorf("missing library: %v", err)
	}
	// A library on a volume that is not mounted is not an empty library.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Join(s.Dir, "missing"), link); err != nil {
		t.Skip("symlinks:", err)
	}
	if err := (Store{Dir: link}).CopyTo(filepath.Join(dst, "x")); err == nil {
		t.Error("dangling library link: no error")
	}
	files := t.TempDir()
	if err := os.Rename(link, filepath.Join(files, "a.png")); err != nil {
		t.Fatal(err)
	}
	if err := (Store{Dir: files}).CopyTo(filepath.Join(dst, "y")); err == nil {
		t.Error("dangling file link: no error")
	}
}
