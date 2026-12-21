//go:build unix

package opencode

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// configureProcessGroup puts the child in its own process group so a
// cancellation signal reaches opencode and any helper processes it spawns.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// interruptProcess sends SIGINT to the child's process group. The OpenCode CLI
// handles SIGINT by interrupting its session (including running tool shells);
// SIGKILL would terminate only the CLI process and leave that session running
// in the background service.
func interruptProcess(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	if sigErr := cmd.Process.Signal(syscall.SIGINT); sigErr != nil {
		return sigErr
	}
	return nil
}

// killProcessGroup forcefully stops the child's whole process group. It is
// used for short-lived `opencode api` helper calls when their context is done.
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return cmd.Process.Kill()
}
