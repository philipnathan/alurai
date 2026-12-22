//go:build unix

package filerun

import (
	"os"
	"syscall"
)

func readOpenFlags() int {
	return os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW
}

func logCreateFlags() int {
	return os.O_WRONLY | os.O_APPEND | os.O_CREATE | os.O_EXCL | syscall.O_NONBLOCK | syscall.O_NOFOLLOW
}

func logAppendFlags() int {
	return os.O_WRONLY | os.O_APPEND | syscall.O_NONBLOCK | syscall.O_NOFOLLOW
}
