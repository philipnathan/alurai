//go:build unix

package flow

import (
	"os"
	"syscall"
)

// openFlowFile opens the file without blocking on a FIFO; the caller must
// verify the returned handle's Mode before reading.
func openFlowFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
