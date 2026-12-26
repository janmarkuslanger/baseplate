package media

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// tempPrefix names in-progress uploads; they are not part of the library yet.
const tempPrefix = ".upload-"

// CopyTo copies the library to the directory dst, leaving out in-progress
// uploads. Files keep their mode and modification time (List sorts by it). A
// missing library copies nothing, and a file deleted meanwhile is left out; a
// dangling symlink is an error. The copies are flushed to disk.
func (s Store) CopyTo(dst string) error {
	if _, err := os.Lstat(s.Dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return fs.WalkDir(os.DirFS(s.Dir), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p != "." && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		target := filepath.Join(dst, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if strings.HasPrefix(d.Name(), tempPrefix) {
			return nil
		}
		return copyFile(filepath.Join(s.Dir, filepath.FromSlash(p)), target)
	})
}

// copyFile copies the file src to the new file target. A missing src is no
// error.
func copyFile(src, target string) error {
	in, err := os.Open(src)
	if err != nil {
		if _, lerr := os.Lstat(src); errors.Is(lerr, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	return os.Chtimes(target, info.ModTime(), info.ModTime())
}
