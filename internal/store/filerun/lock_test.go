//go:build unix

package filerun

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"alurai/internal/engine"
)

func createForLock(t *testing.T) (*Store, string, string) {
	t.Helper()
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	id, err := store.CreateRun(engine.RunMeta{FlowName: "lock", FlowYAML: []byte("x")}, testResumeState())
	if err != nil {
		t.Fatal(err)
	}
	return store, id, store.runDir(id)
}

func deadPID(t *testing.T) int {
	t.Helper()
	for pid := 999999; pid > 1000; pid-- {
		if !processAlive(pid) {
			return pid
		}
	}
	t.Fatal("could not find a dead pid")
	return 0
}

func TestLockAcquireReleaseLifecycle(t *testing.T) {
	store, id, dir := createForLock(t)
	lockPath := filepath.Join(dir, "lock")
	info, err := os.Stat(lockPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("lock file stat/perm = %v/%v", info, err)
	}
	content, _ := os.ReadFile(lockPath)
	if strings.TrimSpace(string(content)) != fmt.Sprintf("%d", os.Getpid()) {
		t.Errorf("lock content while held = %q, want current pid", content)
	}
	if err := store.ReleaseRun(id); err != nil {
		t.Fatal(err)
	}
	content, _ = os.ReadFile(lockPath)
	if len(content) != 0 {
		t.Errorf("released lock content = %q, want empty", content)
	}
	if err := store.AcquireRun(id); err != nil {
		t.Fatalf("AcquireRun after release: %v", err)
	}
	content, _ = os.ReadFile(lockPath)
	if strings.TrimSpace(string(content)) != fmt.Sprintf("%d", os.Getpid()) {
		t.Errorf("reacquired lock content = %q", content)
	}
	if err := store.FinishRun(id, engine.StatusSucceeded, "", testResumeState()); err != nil {
		t.Fatal(err)
	}
	content, _ = os.ReadFile(lockPath)
	if len(content) != 0 {
		t.Errorf("lock content after FinishRun = %q, want empty", content)
	}
}

func TestLockRejectsActivePIDWithoutModifyingLock(t *testing.T) {
	store, id, dir := createForLock(t)
	if err := store.ReleaseRun(id); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, "lock")
	original := fmt.Appendf(nil, "%d\n", os.Getpid())
	if err := os.WriteFile(lockPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	err := store.AcquireRun(id)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("locked by process %d", os.Getpid())) {
		t.Fatalf("active lock error = %v", err)
	}
	content, _ := os.ReadFile(lockPath)
	if string(content) != string(original) {
		t.Errorf("active lock modified: %q", content)
	}
	// Lock status must also report locked.
	if locked, err := store.lockStatus(id); err != nil || !locked {
		t.Errorf("lockStatus = %v/%v, want true", locked, err)
	}
}

func TestLockCleansStalePIDAndRejectsMalformedAndSymlink(t *testing.T) {
	store, id, dir := createForLock(t)
	if err := store.ReleaseRun(id); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, "lock")

	dead := deadPID(t)
	if err := os.WriteFile(lockPath, fmt.Appendf(nil, "%d\n", dead), 0o600); err != nil {
		t.Fatal(err)
	}
	if locked, err := store.lockStatus(id); err != nil || locked {
		t.Errorf("stale lockStatus = %v/%v, want false", locked, err)
	}
	if err := store.AcquireRun(id); err != nil {
		t.Fatalf("stale lock acquire: %v", err)
	}
	content, _ := os.ReadFile(lockPath)
	if strings.TrimSpace(string(content)) != fmt.Sprintf("%d", os.Getpid()) {
		t.Errorf("stale lock not replaced with owner pid: %q", content)
	}
	_ = store.ReleaseRun(id)

	// Malformed lock fails closed and is left untouched.
	malformed := []byte("not-a-pid\n")
	if err := os.WriteFile(lockPath, malformed, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.AcquireRun(id); err == nil || !strings.Contains(err.Error(), "invalid lock file") {
		t.Fatalf("malformed lock error = %v", err)
	}
	content, _ = os.ReadFile(lockPath)
	if string(content) != string(malformed) {
		t.Errorf("malformed lock was modified: %q", content)
	}

	// Symlink lock fails closed without touching target.
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("TARGET_UNCHANGED"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, lockPath); err != nil {
		t.Fatal(err)
	}
	if err := store.AcquireRun(id); err == nil {
		t.Fatal("symlink lock must be rejected")
	}
	targetData, _ := os.ReadFile(target)
	if string(targetData) != "TARGET_UNCHANGED" {
		t.Errorf("symlink target modified: %q", targetData)
	}
}

func TestLockConcurrentAcquireSingleWinner(t *testing.T) {
	store, id, _ := createForLock(t)
	if err := store.ReleaseRun(id); err != nil {
		t.Fatal(err)
	}
	const workers = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- store.AcquireRun(id)
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	winners := 0
	for err := range results {
		if err == nil {
			winners++
		} else if !strings.Contains(err.Error(), "locked by") {
			t.Errorf("unexpected concurrent acquire error: %v", err)
		}
	}
	if winners != 1 {
		t.Fatalf("concurrent acquire winners = %d, want 1", winners)
	}
	if err := store.ReleaseRun(id); err != nil {
		t.Fatal(err)
	}
}
