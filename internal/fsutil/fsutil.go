// Package fsutil contains small filesystem helpers shared across packages.
package fsutil

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
)

// Owner identifies the unprivileged account chronyd drops to. A zero Owner
// (Valid == false) means "leave ownership alone", used when not running as root.
type Owner struct {
	Valid    bool
	UID, GID int
	Name     string
}

// LookupOwner resolves the first existing account from names. It returns an
// invalid Owner when the process is not root, since chown would fail anyway.
func LookupOwner(names ...string) (Owner, error) {
	if os.Geteuid() != 0 {
		return Owner{}, nil
	}
	for _, n := range names {
		u, err := user.Lookup(n)
		if err != nil {
			continue
		}
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		return Owner{Valid: true, UID: uid, GID: gid, Name: n}, nil
	}
	return Owner{}, fmt.Errorf("none of the accounts %v exist (set TIME_CHRONY_USER)", names)
}

// WriteFileAtomic writes data to path via a temp file + rename so readers never
// observe a partial file, then applies mode and ownership.
func WriteFileAtomic(path string, data []byte, mode os.FileMode, o Owner) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }() // no-op after a successful rename

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if o.Valid {
		if err := tmp.Chown(o.UID, o.GID); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// MkdirOwned creates dir (and parents) with mode and applies ownership.
func MkdirOwned(dir string, mode os.FileMode, o Owner) error {
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}
	if err := os.Chmod(dir, mode); err != nil {
		return err
	}
	if o.Valid {
		return os.Chown(dir, o.UID, o.GID)
	}
	return nil
}
