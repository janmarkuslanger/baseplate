package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Backup writes a consistent copy of the database file src to the new file
// dst. It reads one snapshot, so other processes may keep writing to src
// meanwhile, and applies no migrations. src must exist and dst must not. The
// copy is readable by its owner only, since it holds password hashes. On
// error dst is removed again.
func Backup(ctx context.Context, src, dst string) (err error) {
	if _, err := os.Stat(src); err != nil {
		return err
	}
	// An absolute path never starts with "file:", which VACUUM INTO would
	// read as a URI.
	if dst, err = filepath.Abs(dst); err != nil {
		return err
	}
	// VACUUM INTO accepts an empty file; creating it here sets the mode and
	// refuses an existing one.
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(dst))
		}
	}()
	if err := f.Close(); err != nil {
		return err
	}
	// mode=rw never creates src. The journal mode stays as it is.
	db, err := sql.Open("sqlite", "file:"+uriPath(src)+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dst); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	return syncFile(dst)
}

// syncFile flushes the file at path to disk.
func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// uriPath escapes the characters with a meaning in SQLite file URIs.
func uriPath(path string) string {
	return strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(path)
}
