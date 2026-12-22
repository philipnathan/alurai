package filerun

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

var lockRegistry = struct {
	sync.Mutex
	active map[string]bool
}{active: map[string]bool{}}

func lockError(runID string, pid int) error {
	if pid > 0 {
		return fmt.Errorf("run %q is locked by process %d", runID, pid)
	}
	return fmt.Errorf("run %q is locked by an active process", runID)
}

func parseLockContent(data []byte) (pid int, empty bool, ok bool) {
	text := strings.TrimSpace(string(data))
	if text == "" {
		return 0, true, true
	}
	if len(text) > 12 {
		return 0, false, false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return 0, false, false
		}
	}
	value, err := strconv.Atoi(text)
	if err != nil || value <= 0 {
		return 0, false, false
	}
	return value, false, true
}

func readLockContent(f *os.File) ([]byte, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLockBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxLockBytes {
		return nil, errors.New("lock file is too large")
	}
	return data, nil
}

func (s *Store) lockKey(runID string) string {
	path := filepath.Join(s.runDir(runID), lockFileName)
	key, _ := filepath.Abs(path)
	return key
}

func (s *Store) acquireLock(runID string) error {
	key := s.lockKey(runID)
	root, _, err := s.openRunRoot(runID)
	if err != nil {
		return fmt.Errorf("run %q: %w", runID, err)
	}
	lockRegistry.Lock()
	defer lockRegistry.Unlock()
	if lockRegistry.active[key] {
		pid := 0
		if data, rerr := readRegularAt(root, lockFileName, maxLockBytes); rerr == nil {
			if v, empty, ok := parseLockContent(data); ok && !empty {
				pid = v
			}
		}
		_ = root.Close()
		return lockError(runID, pid)
	}
	f, err := acquireLockFile(runID, root)
	if err != nil {
		_ = root.Close()
		return err
	}
	lockRegistry.active[key] = true
	s.mu.Lock()
	if s.held == nil {
		s.held = map[string]*heldLock{}
	}
	s.held[runID] = &heldLock{file: f, root: root}
	s.mu.Unlock()
	return nil
}

// AcquireRun acquires the per-run exclusive lock. Active locks are rejected and
// stale locks (dead owner PID) are cleared safely after the OS lock is held.
func (s *Store) AcquireRun(runID string) error {
	if !validRunID(runID) {
		return fmt.Errorf("invalid run id %q", runID)
	}
	root, _, err := s.openRunRoot(runID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("run %q not found: %w", runID, fs.ErrNotExist)
		}
		return fmt.Errorf("run %q: %w", runID, err)
	}
	_ = root.Close()
	return s.acquireLock(runID)
}

func (s *Store) releaseLock(runID string) error {
	key := s.lockKey(runID)
	lockRegistry.Lock()
	defer lockRegistry.Unlock()
	s.mu.Lock()
	held := s.held[runID]
	delete(s.held, runID)
	s.mu.Unlock()
	if held == nil {
		return nil
	}
	err := releaseLockFile(held.file, held.root)
	_ = held.root.Close()
	delete(lockRegistry.active, key)
	return err
}

// ReleaseRun releases the current process's lock for runID, if held.
func (s *Store) ReleaseRun(runID string) error {
	if !validRunID(runID) {
		return nil
	}
	return s.releaseLock(runID)
}

// lockStatus reports whether the run's lock is held by a live process without
// modifying the lock file. Malformed locks fail closed as locked.
func (s *Store) lockStatus(runID string) (bool, error) {
	locked, _, err := s.lockStatusPID(runID)
	return locked, err
}

func (s *Store) lockStatusPID(runID string) (bool, int, error) {
	key := s.lockKey(runID)
	lockRegistry.Lock()
	if lockRegistry.active[key] {
		lockRegistry.Unlock()
		return true, os.Getpid(), nil
	}
	lockRegistry.Unlock()
	root, _, err := s.openRunRoot(runID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, 0, nil
		}
		return true, 0, err
	}
	defer root.Close()
	data, err := readRegularAt(root, lockFileName, maxLockBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, 0, nil
		}
		var be *boundedFileError
		if errors.As(err, &be) && be.kind == boundedNotFound {
			return false, 0, nil
		}
		return true, 0, err
	}
	pid, empty, valid := parseLockContent(data)
	if !valid {
		return true, 0, errors.New("invalid lock file")
	}
	if empty {
		return false, 0, nil
	}
	if pid == os.Getpid() || processAlive(pid) {
		return true, pid, nil
	}
	return false, pid, nil
}
