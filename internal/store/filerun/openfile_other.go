//go:build !unix

package filerun

import "os"

func readOpenFlags() int {
	return os.O_RDONLY
}

func logCreateFlags() int {
	return os.O_WRONLY | os.O_APPEND | os.O_CREATE | os.O_EXCL
}

func logAppendFlags() int {
	return os.O_WRONLY | os.O_APPEND
}
