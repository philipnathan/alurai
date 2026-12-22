//go:build !unix

package filerun

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
)

// acquireLockFile creates the lock file exclusively with O_EXCL and writes the
// current PID. Without a kernel advisory lock there is no safe stale-lock
// takeover: any existing entry (live PID, malformed, or empty while another
// process may be writing its PID) fails closed. The file is removed on release
// so a later O_EXCL create can succeed.
func acquireLockFile(runID string, root *os.Root) (*os.File, error) {
	f, err := root.OpenFile(lockFileName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		if _, werr := f.WriteString(strconv.Itoa(os.Getpid()) + "\n"); werr != nil {
			_ = f.Close()
			_ = root.Remove(lockFileName)
			return nil, fmt.Errorf("failed to write lock file for run %q: %w", runID, werr)
		}
		if serr := f.Sync(); serr != nil {
			_ = f.Close()
			_ = root.Remove(lockFileName)
			return nil, fmt.Errorf("failed to sync lock file for run %q: %w", runID, serr)
		}
		_ = f.Chmod(0o600)
		return f, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("failed to open lock file for run %q: %w", runID, err)
	}
	info, lerr := root.Lstat(lockFileName)
	if lerr != nil {
		return nil, fmt.Errorf("failed to open lock file for run %q: %w", runID, lerr)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid lock file for run %q: not a regular file", runID)
	}
	data, rerr := readRegularAt(root, lockFileName, maxLockBytes)
	if rerr != nil {
		return nil, fmt.Errorf("invalid lock file for run %q: %w", runID, rerr)
	}
	pid, empty, valid := parseLockContent(data)
	if !valid {
		return nil, fmt.Errorf("invalid lock file for run %q", runID)
	}
	if empty {
		return nil, lockError(runID, 0)
	}
	// No reliable cross-platform liveness probe exists here, so any recorded
	// owner fails closed and stale locks are not taken over automatically.
	return nil, lockError(runID, pid)
}

func releaseLockFile(f *os.File, root *os.Root) error {
	if err := f.Close(); err != nil {
		return err
	}
	if err := root.Remove(lockFileName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func processAlive(pid int) bool {
	return pid > 0
}
