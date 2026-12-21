//go:build !unix

package flow

import "os"

// openFlowFile opens the file; the caller must verify the handle's Mode before
// reading.
func openFlowFile(path string) (*os.File, error) {
	return os.Open(path)
}
