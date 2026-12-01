package outfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

// An output has the mode of any new file the user creates: 0666 less the
// umask.
func TestCreateUsesTheUsualMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	if err := Create(path, []byte("x")); err != nil {
		t.Fatal(err)
	}
	usual := filepath.Join(dir, "usual")
	if err := os.WriteFile(usual, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	got, err1 := os.Stat(path)
	want, err2 := os.Stat(usual)
	if err1 != nil || err2 != nil || got.Mode() != want.Mode() {
		t.Fatalf("mode %v, want %v (%v, %v)", got.Mode(), want.Mode(), err1, err2)
	}
}

// failRemove makes every removal fail until the test ends.
func failRemove(t *testing.T) error {
	t.Helper()
	errNo := errors.New("removal refused")
	remove = func(string) error { return errNo }
	t.Cleanup(func() { remove = os.Remove })
	return errNo
}

// A published output whose temporary file stays is a *LeftoverError: the
// destination holds the bytes and the error names the temporary file.
func TestPublishLeavesTemporary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	p, err := Prepare(path, []byte("bytes"))
	if err != nil {
		t.Fatal(err)
	}
	errNo := failRemove(t)
	err = p.Publish()
	var left *LeftoverError
	if !errors.As(err, &left) || !errors.Is(err, errNo) || left.Temp != p.temp {
		t.Fatalf("err = %v, want a LeftoverError for %s", err, p.temp)
	}
	if got, _ := os.ReadFile(path); string(got) != "bytes" {
		t.Fatalf("destination holds %q", got)
	}
	want := "written, but the temporary file " + p.temp + " could not be removed: removal refused"
	if err.Error() != want {
		t.Fatalf("message %q", err)
	}
}

// A refused publish whose temporary file cannot be removed reports both,
// and is still ErrExists.
func TestPublishRefusedAndDiscardFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(path, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Prepare(path, []byte("new"))
	if err != nil {
		t.Fatal(err)
	}
	_ = failRemove(t)
	err = p.Publish()
	if !errors.Is(err, ErrExists) || !strings.Contains(err.Error(), "the temporary file "+p.temp+" could not be removed: removal refused") {
		t.Fatalf("err = %v", err)
	}
	var left *LeftoverError
	if errors.As(err, &left) {
		t.Fatal("a refused publish was reported as written")
	}
}

// Discarding an output whose temporary file is already gone succeeds; a
// failed removal is reported.
func TestDiscard(t *testing.T) {
	p, err := Prepare(filepath.Join(t.TempDir(), "plan.json"), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	_ = failRemove(t)
	if err := p.Discard(); err == nil || !strings.Contains(err.Error(), p.temp) {
		t.Fatalf("err = %v", err)
	}
	remove = os.Remove
	if err := p.Discard(); err != nil {
		t.Fatal(err)
	}
	if err := p.Discard(); err != nil {
		t.Fatalf("second discard: %v", err)
	}
}
