package filerun

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"time"
)

const (
	runIDTimeLayout = "20060102T150405Z"
	runIDRandBytes  = 4 // 8 hex characters
)

// formatRunID builds YYYYMMDDTHHMMSSZ-<8 hex> in UTC.
func formatRunID(now time.Time, random []byte) string {
	return now.UTC().Format(runIDTimeLayout) + "-" + hex.EncodeToString(random)
}

func newRunID(now time.Time, r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	var b [runIDRandBytes]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("failed to generate random run id: %w", err)
	}
	return formatRunID(now, b[:]), nil
}
