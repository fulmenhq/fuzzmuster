package replay

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"testing"
)

func TestWalk(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("replay is unsupported on Windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, "a", "b"), 0o755))
	must(os.WriteFile(filepath.Join(outside, "x"), nil, 0o600))
	for i := range walkBatch*2 + 3 {
		must(os.WriteFile(filepath.Join(root, "a", "f"+strconv.Itoa(i)), nil, 0o600))
	}
	must(os.WriteFile(filepath.Join(root, "a", "b", "g"), nil, 0o600))
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip("no symlinks")
	}
	var seen []string
	must(walk(root, func(p string, d fs.DirEntry) error {
		rel, _ := filepath.Rel(root, p)
		seen = append(seen, rel)
		return nil
	}))
	sort.Strings(seen)
	if len(seen) != walkBatch*2+3+5 { // ., a, a/b, a/b/g, link, the files
		t.Fatalf("%d entries: %v", len(seen), seen[:8])
	}
	for _, s := range seen {
		if s == filepath.Join("link", "x") {
			t.Fatal("followed a link")
		}
	}
	stop := errors.New("stop")
	n := 0
	err := walk(root, func(string, fs.DirEntry) error {
		if n++; n == 10 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || n != 10 {
		t.Fatalf("stop: %v after %d", err, n)
	}
}

// Shared sources are read once and the sources themselves are not counted,
// matching the planner's seed entry limit.
func TestSeedFileKeysCounting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("replay is unsupported on Windows")
	}
	dir := t.TempDir()
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)), []byte{byte(i)}, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := seedFileKeys([]string{dir, dir, filepath.Join(dir, "0")})
	if err != nil || len(keys) != 3 {
		t.Fatalf("%d keys, %v", len(keys), err)
	}
}

// Exactly the limit is admitted; one more entry is not.
func TestSeedFileKeysLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("replay is unsupported on Windows")
	}
	saved := seedEntryLimit
	t.Cleanup(func() { seedEntryLimit = saved })
	seedEntryLimit = 3
	dir := t.TempDir()
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := seedFileKeys([]string{dir, dir}); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "3"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := seedFileKeys([]string{dir}); err == nil {
		t.Fatal("past the limit admitted")
	}
}
