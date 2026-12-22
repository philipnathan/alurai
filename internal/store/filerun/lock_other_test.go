//go:build !unix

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

func createForOtherLock(t *testing.T) (*Store, string, string) {
	t.Helper()
	store, _ := fixedStore(t, time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC))
	id, err := store.CreateRun(engine.RunMeta{FlowName: "lock", FlowYAML: []byte("x")}, testResumeState())
	if err != nil {
		t.Fatal(err)
	}
	return store, id, store.runDir(id)
}

func TestNonUnixAcquireLockFileExclusive(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := filepath.Join(dir, lockFileName)
	f, err := acquireLockFile("run", root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireLockFile("run", root); err == nil || !strings.Contains(err.Error(), "locked by process") {
		t.Fatalf("second acquireLockFile error = %v", err)
	}
	if err := releaseLockFile(f, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("lock file not removed on release: %v", err)
	}
	f2, err := acquireLockFile("run", root)
	if err != nil {
		t.Fatalf("reacquire after release: %v", err)
	}
	_ = releaseLockFile(f2, root)
}

func TestNonUnixAcquireLockFileFailsClosedOnExistingEntries(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := filepath.Join(dir, lockFileName)
	for _, tc := range []struct {
		name string
		data string
		want string
	}{
		{"live pid", fmt.Sprintf("%d\n", os.Getpid()), "locked by process"},
		{"empty", "", "locked by"},
		{"malformed", "not-a-pid\n", "invalid lock file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := acquireLockFile("run", root); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("acquireLockFile error = %v, want %q", err, tc.want)
			}
			content, _ := os.ReadFile(path)
			if string(content) != tc.data {
				t.Errorf("lock modified: %q", content)
			}
			_ = os.Remove(path)
		})
	}
}

func TestNonUnixLockRejectsSecondAndConcurrentAcquire(t *testing.T) {
	store, id, _ := createForOtherLock(t)
	if err := store.AcquireRun(id); err == nil || !strings.Contains(err.Error(), "locked by process") {
		t.Fatalf("second acquire error = %v", err)
	}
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
