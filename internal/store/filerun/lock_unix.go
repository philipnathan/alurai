//go:build unix

package filerun

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"syscall"
)

// openLockFile opens or exclusively creates the lock entry relative to a
// verified run directory handle. An existing entry must be a regular file; a
// symlink or non-regular entry is rejected without following it.
func openLockFile(runID string, root *os.Root) (*os.File, error) {
	createFlags := os.O_RDWR | os.O_CREATE | os.O_EXCL | syscall.O_NOFOLLOW
	for attempt := 0; attempt < 3; attempt++ {
		f, err := root.OpenFile(lockFileName, createFlags, 0o600)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("failed to open lock file for run %q: %w", runID, err)
		}
		info, lerr := root.Lstat(lockFileName)
		if lerr != nil {
			if errors.Is(lerr, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("failed to open lock file for run %q: %w", runID, lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("invalid lock file for run %q: not a regular file", runID)
		}
		f, err = root.OpenFile(lockFileName, os.O_RDWR|syscall.O_NOFOLLOW, 0)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("failed to open lock file for run %q: %w", runID, err)
		}
		opened, serr := f.Stat()
		if serr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			_ = f.Close()
			return nil, fmt.Errorf("invalid lock file for run %q: not a regular file", runID)
		}
		return f, nil
	}
	return nil, fmt.Errorf("failed to open lock file for run %q: %w", runID, fs.ErrNotExist)
}

// acquireLockFile opens (or creates) the lock file, takes an exclusive
// non-blocking flock, rejects a lock owned by a live process, and records the
// current PID. A dead owner's PID is cleared only after the flock is held.
func acquireLockFile(runID string, root *os.Root) (*os.File, error) {
	f, err := openLockFile(runID, root)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("invalid lock file for run %q: not a regular file", runID)
	}
	locked, err := tryLockExclusive(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to lock run %q: %w", runID, err)
	}
	if !locked {
		data, _ := readLockContent(f)
		_ = f.Close()
		pid := 0
		if v, empty, ok := parseLockContent(data); ok && !empty {
			pid = v
		}
		return nil, lockError(runID, pid)
	}
	content, err := readLockContent(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("invalid lock file for run %q: %w", runID, err)
	}
	pid, empty, valid := parseLockContent(content)
	if !valid {
		_ = f.Close()
		return nil, fmt.Errorf("invalid lock file for run %q", runID)
	}
	if !empty && (pid == os.Getpid() || processAlive(pid)) {
		_ = f.Close()
		return nil, lockError(runID, pid)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to update lock file for run %q: %w", runID, err)
	}
	if err := f.Truncate(0); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to clear stale lock for run %q: %w", runID, err)
	}
	if _, err := f.WriteString(strconv.Itoa(os.Getpid()) + "\n"); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to write lock file for run %q: %w", runID, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to sync lock file for run %q: %w", runID, err)
	}
	_ = f.Chmod(0o600)
	return f, nil
}

// releaseLockFile truncates the lock content, unlocks the flock, and closes the
// file. The lock file itself stays in place and is reused by later runs.
func releaseLockFile(f *os.File, _ *os.Root) error {
	_, _ = f.Seek(0, io.SeekStart)
	_ = f.Truncate(0)
	_ = f.Sync()
	_ = unlockFile(f)
	return f.Close()
}

func tryLockExclusive(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return false, nil
	}
	return false, err
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	if errors.Is(err, syscall.ESRCH) {
		return false
	}
	if errors.Is(err, syscall.EPERM) {
		return true
	}
	return true
}
