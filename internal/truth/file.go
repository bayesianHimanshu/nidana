package truth

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// MakeDir makes dir, for its owner only. If dir exists already and others can
// open it, that is an error: changing the rights of a folder that may hold other
// things is up to its owner.
func MakeDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("others can open %s; run: chmod 700 %s", dir, dir)
	}
	return nil
}

// Create writes v as JSON to a new file. If the file exists,
// errors.Is(err, fs.ErrExist) is true and the file stays as it is.
//
// Like Replace, it writes a temporary file first and then gives it its real
// name in one step. So after a crash, the file is whole or not there.
func Create(path string, v any) error {
	// Link gives a file a second name, and fails if that name is taken.
	return write(path, v, os.Link)
}

// Replace writes v as JSON to a file, in place of what was there.
func Replace(path string, v any) error {
	return write(path, v, os.Rename)
}

// Remove deletes a file. It is no error if there is none.
func Remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func write(path string, v any, finish func(tmp, path string) error) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	// CreateTemp gives rights to the owner only.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".unfinished-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // after a rename it is gone already

	_, err = tmp.Write(append(raw, '\n'))
	if err == nil {
		err = tmp.Sync() // onto the disk, so that it survives a power cut
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := finish(tmp.Name(), path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// syncDir puts the names in a folder onto the disk. Syncing a file does not
// include its name.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
