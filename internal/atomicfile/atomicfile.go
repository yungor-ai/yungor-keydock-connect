// Package atomicfile replaces destination files through a same-directory
// temporary file so concurrent readers never observe partial content.
package atomicfile

import (
	"io/fs"
	"os"
	"path/filepath"
)

// Write replaces path with data using permissions perm. The parent directory
// is created when missing, and the data is flushed to disk before the rename.
func Write(path string, data []byte, perm fs.FileMode) error {
	return WriteBeforeReplace(path, data, perm, nil)
}

// WriteBeforeReplace runs beforeReplace after the temporary file is complete,
// immediately before replacing path. A callback error leaves path untouched.
func WriteBeforeReplace(path string, data []byte, perm fs.FileMode, beforeReplace func() error) (err error) {
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".keydock-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(perm); err == nil {
		if _, err = f.Write(data); err == nil {
			err = f.Sync()
		}
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if beforeReplace != nil {
		if err = beforeReplace(); err != nil {
			return err
		}
	}
	return replace(f.Name(), path)
}
