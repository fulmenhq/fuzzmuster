package outfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

func TestCreateWritesAndLeavesNoTemporary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	if err := Create(path, []byte("{}\n")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "{}\n" {
		t.Fatalf("read %q, %v", got, err)
	}
	if names := entries(t, dir); len(names) != 1 {
		t.Fatalf("directory holds %v", names)
	}
}

func TestCreateNeverReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(path, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Create(path, []byte("new")); !errors.Is(err, ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "keep" {
		t.Fatalf("existing file replaced: %q", got)
	}
	if names := entries(t, dir); len(names) != 1 {
		t.Fatalf("temporary file left behind: %v", names)
	}
}

// A dangling symbolic link at the path is not followed or replaced.
func TestCreateRefusesDanglingLink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Symlink(target, path); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on this Windows host")
		}
		t.Fatal(err)
	}
	if err := Create(path, []byte("new")); !errors.Is(err, ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
	if _, err := os.Lstat(target); err == nil {
		t.Fatal("the link target was created")
	}
}

// Of many concurrent writers, exactly one succeeds and the file holds its
// bytes.
func TestCreateConcurrentWritersOneWins(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	const n = 16
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = Create(path, []byte{byte('a' + i)})
		}()
	}
	wg.Wait()
	won := -1
	for i, err := range errs {
		switch {
		case err == nil && won >= 0:
			t.Fatalf("writers %d and %d both succeeded", won, i)
		case err == nil:
			won = i
		case !errors.Is(err, ErrExists):
			t.Fatalf("writer %d: %v", i, err)
		}
	}
	if got, _ := os.ReadFile(path); won < 0 || string(got) != string([]byte{byte('a' + won)}) {
		t.Fatalf("winner %d, file %q", won, got)
	}
	if names := entries(t, dir); len(names) != 1 {
		t.Fatalf("temporary files left behind: %v", names)
	}
}

func TestCreateMissingDirectory(t *testing.T) {
	err := Create(filepath.Join(t.TempDir(), "absent", "plan.json"), []byte("x"))
	if err == nil || errors.Is(err, ErrExists) {
		t.Fatalf("err = %v", err)
	}
}
