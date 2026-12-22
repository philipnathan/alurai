package filerun

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// openVerifiedDir opens name below parent after verifying the entry is a real
// directory (not a symlink). The lstat metadata is compared with the opened
// directory handle to close the check/open race; all later operations use the
// returned handle, which stays pinned to the verified directory.
func openVerifiedDir(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s must not be a symlink", name)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", name)
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := dir.Stat(".")
	if err != nil {
		_ = dir.Close()
		return nil, err
	}
	if !os.SameFile(info, opened) {
		_ = dir.Close()
		return nil, fmt.Errorf("%s changed while opening", name)
	}
	return dir, nil
}

func ensureChildDir(parent *os.Root, name string, create bool) error {
	info, err := parent.Lstat(name)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s must not be a symlink", name)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is not a directory", name)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !create {
		return err
	}
	if err := parent.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// ensureDirPerm applies perm to the already-opened directory itself via its
// file descriptor, never through a path that could resolve to a symlink.
func ensureDirPerm(dir *os.Root, perm os.FileMode) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Perm() == perm {
		return nil
	}
	return f.Chmod(perm)
}

// openRunsRoot opens <project>/.alurai/runs through verified directory handles.
// Every component is required to be a real directory, not a symlink.
func (s *Store) openRunsRoot(create bool) (*os.Root, error) {
	project, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, fmt.Errorf("failed to open project root: %w", err)
	}
	defer project.Close()

	if err := ensureChildDir(project, ".alurai", create); err != nil {
		return nil, fmt.Errorf("unsafe run state directory: %w", err)
	}
	alurai, err := openVerifiedDir(project, ".alurai")
	if err != nil {
		return nil, fmt.Errorf("unsafe run state directory: %w", err)
	}
	defer alurai.Close()

	if err := ensureChildDir(alurai, "runs", create); err != nil {
		return nil, fmt.Errorf("unsafe runs directory: %w", err)
	}
	runs, err := openVerifiedDir(alurai, "runs")
	if err != nil {
		return nil, fmt.Errorf("unsafe runs directory: %w", err)
	}
	if create {
		if err := ensureDirPerm(alurai, 0o700); err != nil {
			_ = runs.Close()
			return nil, fmt.Errorf("failed to secure run state directory: %w", err)
		}
		if err := ensureDirPerm(runs, 0o700); err != nil {
			_ = runs.Close()
			return nil, fmt.Errorf("failed to secure runs directory: %w", err)
		}
	}
	return runs, nil
}

// openRunRoot opens a verified handle to <project>/.alurai/runs/<run-id>.
func (s *Store) openRunRoot(runID string) (*os.Root, string, error) {
	dir := s.runDir(runID)
	runs, err := s.openRunsRoot(false)
	if err != nil {
		return nil, dir, err
	}
	defer runs.Close()
	root, err := openVerifiedDir(runs, runID)
	if err != nil {
		return nil, dir, fmt.Errorf("run directory %s: %w", runID, err)
	}
	return root, dir, nil
}

type boundedFileError struct {
	kind boundedFileErrorKind
	err  error
}

type boundedFileErrorKind int

const (
	boundedRead boundedFileErrorKind = iota
	boundedNotFound
	boundedDirectory
	boundedNotRegular
)

func (e *boundedFileError) Error() string {
	switch e.kind {
	case boundedNotFound:
		return "not found"
	case boundedDirectory:
		return "is a directory, not a file"
	case boundedNotRegular:
		return "is not a regular file"
	default:
		if e.err != nil {
			return "cannot be read: " + e.err.Error()
		}
		return "cannot be read"
	}
}

func (e *boundedFileError) Unwrap() error { return e.err }

func classifyRootFileError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return &boundedFileError{kind: boundedNotFound, err: err}
	}
	return &boundedFileError{kind: boundedRead, err: err}
}

// readRegularAt reads a bounded regular file relative to a verified directory
// handle. Symlinks, FIFOs, devices, and directories are rejected without
// following or blocking.
func readRegularAt(root *os.Root, name string, limit int64) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, classifyRootFileError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, &boundedFileError{kind: boundedNotRegular}
	}
	if info.IsDir() {
		return nil, &boundedFileError{kind: boundedDirectory}
	}
	if !info.Mode().IsRegular() {
		return nil, &boundedFileError{kind: boundedNotRegular}
	}
	if info.Size() > limit {
		return nil, &boundedFileError{kind: boundedRead, err: fs.ErrInvalid}
	}
	f, err := root.OpenFile(name, readOpenFlags(), 0)
	if err != nil {
		return nil, classifyRootFileError(err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, &boundedFileError{kind: boundedRead, err: err}
	}
	if opened.IsDir() {
		return nil, &boundedFileError{kind: boundedDirectory}
	}
	if !opened.Mode().IsRegular() {
		return nil, &boundedFileError{kind: boundedNotRegular}
	}
	if !os.SameFile(info, opened) {
		return nil, &boundedFileError{kind: boundedRead, err: errors.New("file changed while reading")}
	}
	if opened.Size() > limit {
		return nil, &boundedFileError{kind: boundedRead, err: fs.ErrInvalid}
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, &boundedFileError{kind: boundedRead, err: err}
	}
	if int64(len(data)) > limit {
		return nil, &boundedFileError{kind: boundedRead, err: fs.ErrInvalid}
	}
	return data, nil
}

// openLogFileAt opens alurai.log.jsonl relative to a verified run directory
// handle. New files are created exclusively; existing entries must be regular
// files. Non-blocking opens plus the regular-file check keep FIFOs/devices from
// hanging or accepting log writes.
func openLogFileAt(root *os.Root) (*os.File, error) {
	f, err := root.OpenFile(logFileName, logCreateFlags(), 0o600)
	if err == nil {
		if verr := verifyLogFile(f, nil); verr != nil {
			_ = f.Close()
			return nil, verr
		}
		return f, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return nil, classifyRootFileError(err)
	}
	info, lerr := root.Lstat(logFileName)
	if lerr != nil {
		return nil, classifyRootFileError(lerr)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, &boundedFileError{kind: boundedNotRegular}
	}
	if info.IsDir() {
		return nil, &boundedFileError{kind: boundedDirectory}
	}
	if !info.Mode().IsRegular() {
		return nil, &boundedFileError{kind: boundedNotRegular}
	}
	f, err = root.OpenFile(logFileName, logAppendFlags(), 0)
	if err != nil {
		return nil, classifyRootFileError(err)
	}
	if verr := verifyLogFile(f, info); verr != nil {
		_ = f.Close()
		return nil, verr
	}
	return f, nil
}

func verifyLogFile(f *os.File, expected os.FileInfo) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() {
		return &boundedFileError{kind: boundedDirectory}
	}
	if !info.Mode().IsRegular() {
		return &boundedFileError{kind: boundedNotRegular}
	}
	if expected != nil && !os.SameFile(expected, info) {
		return errors.New("log file changed while opening")
	}
	return nil
}
