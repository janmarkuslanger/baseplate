package baseplate

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/janmarkuslanger/baseplate/internal/media"
	"github.com/janmarkuslanger/baseplate/storage/sqlite"
)

// Contents of the data directory, and so of a backup.
const (
	dbFile    = "baseplate.db"
	mediaName = "media"
)

// partialSuffix marks the database of an unfinished backup. It gets its real
// name last, so an interrupted backup holds no baseplate.db.
const partialSuffix = ".partial"

// backupCmd copies the database and the media library to a new directory
// that works as a data directory. It runs instead of Setup, which would
// migrate the database: a backup taken with a new binary before an update
// holds the old state.
func (a *App) backupCmd(ctx context.Context, args []string, stdout io.Writer) error {
	fsys := flag.NewFlagSet("backup", flag.ContinueOnError)
	fsys.SetOutput(stdout)
	fsys.Usage = func() { fmt.Fprintln(stdout, "usage: backup DIR") }
	if err := fsys.Parse(args); err != nil {
		return err
	}
	dir := fsys.Arg(0)
	if fsys.NArg() != 1 || dir == "" {
		return errors.New("usage: backup DIR")
	}
	a.cfg.LoadEnv()
	a.cfg.defaults()
	if a.cfg.Store != nil {
		return errors.New("backup: the site uses its own storage (Config.Store); back it up with the tools of that database")
	}
	if err := backup(ctx, a.cfg.DataDir, a.cfg.DistDir, dir); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	fmt.Fprintf(stdout, "backed up %s to %s\n", a.cfg.DataDir, dir)
	return nil
}

// backup copies the data directory dataDir to dir, which must be missing or
// empty and outside the directories served to visitors: the media library and
// distDir. On error it removes what it wrote.
func backup(ctx context.Context, dataDir, distDir, dir string) (err error) {
	db := filepath.Join(dataDir, dbFile)
	if _, err := os.Stat(db); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	lib := media.Store{Dir: filepath.Join(dataDir, mediaName)}
	if err := checkPrivate(dir, lib.Dir, distDir); err != nil {
		return err
	}
	files, err := os.ReadDir(dir)
	created := errors.Is(err, fs.ErrNotExist)
	if err != nil && !created {
		return err
	}
	if len(files) > 0 {
		return fmt.Errorf("%s is not empty", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if created {
		defer func() {
			if err != nil {
				err = errors.Join(err, os.Remove(dir))
			}
		}()
	}
	// Again, now that dir exists: on a case-insensitive file system it may
	// itself be a library that was missing before.
	if err := checkPrivate(dir, lib.Dir, distDir); err != nil {
		return err
	}
	// The database comes first: media files are written before the content
	// using them, so the copied library has every file the copy refers to.
	partial := filepath.Join(dir, dbFile+partialSuffix)
	if err := sqlite.Backup(ctx, db, partial); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	target := filepath.Join(dir, mediaName)
	if err := lib.CopyTo(target); err != nil {
		return errors.Join(fmt.Errorf("media: %w", err), os.RemoveAll(target), os.Remove(partial))
	}
	if err := os.Rename(partial, filepath.Join(dir, dbFile)); err != nil {
		return errors.Join(err, os.RemoveAll(target), os.Remove(partial))
	}
	return nil
}

// checkPrivate returns an error if dir is inside one of the public
// directories.
func checkPrivate(dir string, public ...string) error {
	for _, p := range public {
		in, err := inside(dir, p)
		if err != nil {
			return err
		}
		if in {
			return fmt.Errorf("%s is inside %s, whose files are public", dir, p)
		}
	}
	return nil
}

// inside reports whether path is root or lies below it, following symlinks.
// Neither needs to exist.
func inside(path, root string) (bool, error) {
	path, err := resolve(path)
	if err != nil {
		return false, err
	}
	if root, err = resolve(root); err != nil {
		return false, err
	}
	rootInfo, err := os.Stat(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	for {
		if path == root {
			return true, nil
		}
		// SameFile also finds root spelled in another case.
		if info, err := os.Stat(path); err == nil && rootInfo != nil && os.SameFile(info, rootInfo) {
			return true, nil
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false, nil
		}
		path = parent
	}
}

// resolve returns path as an absolute path with the symlinks of its existing
// part resolved.
func resolve(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if err == nil || !errors.Is(err, fs.ErrNotExist) || filepath.Dir(path) == path {
		return real, err
	}
	parent, err := resolve(filepath.Dir(path))
	return filepath.Join(parent, filepath.Base(path)), err
}
