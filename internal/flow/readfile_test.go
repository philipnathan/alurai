package flow

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// countingReader yields n zero bytes and records how many bytes were consumed.
type countingReader struct {
	remaining int
	read      int
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if n > r.remaining {
		n = r.remaining
	}
	for i := 0; i < n; i++ {
		p[i] = 'x'
	}
	r.remaining -= n
	r.read += n
	return n, nil
}

func TestReadBoundedContentRejectsGrowthAfterStat(t *testing.T) {
	const limit = int64(1024)
	r := &countingReader{remaining: int(limit) + 100}
	_, err := readBoundedContent(r, limit)
	if err == nil {
		t.Fatal("expected too-large error when stream exceeds limit")
	}
	var fe *boundedFileError
	if !errors.As(err, &fe) || fe.kind != boundedFileTooLarge {
		t.Fatalf("error = %v, want boundedFileTooLarge", err)
	}
	if fe.limit != limit {
		t.Errorf("limit = %d, want %d", fe.limit, limit)
	}
	if r.read != int(limit)+1 {
		t.Errorf("read %d bytes, want limit+1 (%d)", r.read, limit+1)
	}
}

func TestReadBoundedContentAcceptsExactLimit(t *testing.T) {
	const limit = int64(1024)
	r := &countingReader{remaining: int(limit)}
	data, err := readBoundedContent(r, limit)
	if err != nil {
		t.Fatalf("readBoundedContent: %v", err)
	}
	if int64(len(data)) != limit {
		t.Errorf("len(data) = %d, want %d", len(data), limit)
	}
	if r.read != int(limit) {
		t.Errorf("read %d bytes, want %d", r.read, limit)
	}
	if !bytes.Equal(data, bytes.Repeat([]byte("x"), int(limit))) {
		t.Errorf("unexpected content")
	}
}
