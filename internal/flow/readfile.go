package flow

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
)

// MaxPromptFileBytes bounds how much of a referenced prompt file Alurai reads
// into memory per file per reference.
const MaxPromptFileBytes = MaxFlowFileBytes

type boundedFileErrorKind int

const (
	boundedFileRead boundedFileErrorKind = iota
	boundedFileNotFound
	boundedFileDirectory
	boundedFileNotRegular
	boundedFileTooLarge
)

type boundedFileError struct {
	kind  boundedFileErrorKind
	size  int64
	limit int64
	err   error
}

func (e *boundedFileError) Error() string {
	switch e.kind {
	case boundedFileNotFound:
		if e.err != nil {
			return fmt.Sprintf("file not found: %v", e.err)
		}
		return "file not found"
	case boundedFileDirectory:
		return "is a directory, not a file"
	case boundedFileNotRegular:
		return "is not a regular file"
	case boundedFileTooLarge:
		if e.size >= 0 {
			return fmt.Sprintf("is too large (%d bytes; limit %d bytes)", e.size, e.limit)
		}
		return fmt.Sprintf("is too large (limit %d bytes)", e.limit)
	default:
		if e.err != nil {
			return fmt.Sprintf("cannot be read: %v", e.err)
		}
		return "cannot be read"
	}
}

func (e *boundedFileError) Unwrap() error { return e.err }

// readBoundedRegularFile opens path without blocking on FIFOs, verifies on the
// open handle that it is a regular file, checks the size limit, and reads at
// most limit+1 bytes. The stat check and the bounded read share the same handle
// so a path swapped after an earlier stat cannot redirect the read to a
// FIFO/device or exceed the limit.
func readBoundedRegularFile(path string, limit int64) ([]byte, error) {
	file, err := openFlowFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, &boundedFileError{kind: boundedFileNotFound, err: err}
		}
		return nil, &boundedFileError{kind: boundedFileRead, err: err}
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, &boundedFileError{kind: boundedFileRead, err: err}
	}
	if info.IsDir() {
		return nil, &boundedFileError{kind: boundedFileDirectory}
	}
	if !info.Mode().IsRegular() {
		return nil, &boundedFileError{kind: boundedFileNotRegular}
	}
	if info.Size() > limit {
		return nil, &boundedFileError{kind: boundedFileTooLarge, size: info.Size(), limit: limit}
	}
	return readBoundedContent(file, limit)
}

// readBoundedContent reads at most limit+1 bytes from r and rejects content
// larger than limit. Reading limit+1 bytes is enough to detect growth after the
// initial stat without buffering the whole oversized file.
func readBoundedContent(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, &boundedFileError{kind: boundedFileRead, err: err}
	}
	if int64(len(data)) > limit {
		return nil, &boundedFileError{kind: boundedFileTooLarge, size: -1, limit: limit}
	}
	return data, nil
}

// wrapFlowFileError keeps the existing LoadFile error messages while sharing
// the bounded reader with prompt file includes.
func wrapFlowFileError(path string, err error) error {
	var fe *boundedFileError
	if errors.As(err, &fe) {
		switch fe.kind {
		case boundedFileNotFound, boundedFileRead:
			if fe.err != nil {
				return fmt.Errorf("failed to read flow file %q: %w", path, fe.err)
			}
			return fmt.Errorf("failed to read flow file %q: %v", path, fe)
		case boundedFileDirectory:
			return fmt.Errorf("flow path %q is a directory, not a file", path)
		case boundedFileNotRegular:
			return fmt.Errorf("flow path %q is not a regular file", path)
		case boundedFileTooLarge:
			if fe.size >= 0 {
				return fmt.Errorf("flow file %q is too large (%d bytes; limit %d bytes)", path, fe.size, fe.limit)
			}
			return fmt.Errorf("flow file %q is too large (limit %d bytes)", path, fe.limit)
		}
	}
	return fmt.Errorf("failed to read flow file %q: %w", path, err)
}
