package plan

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// swapBefore runs swap once, just before the named entry is opened, as a
// concurrent writer could between listing and opening.
func swapBefore(t *testing.T, name string, swap func()) {
	t.Helper()
	done := false
	beforeOpen = func(n string) {
		if n == name && !done {
			done = true
			swap()
		}
	}
	t.Cleanup(func() { beforeOpen = func(string) {} })
}

func manifestOf(t *testing.T, dir, root string) error {
	t.Helper()
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	done := make(chan error, 1)
	go func() {
		_, err := (&DirSeeds{Root: r}).Manifest(root)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the seed walk blocked")
		return nil
	}
}

func seedTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, p := range []string{"seeds/a.txt", "seeds/sub/b.txt", "other/c.txt", "elsewhere/sub/b.txt"} {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Entries swapped after listing are refused, and nothing blocks.
func TestSeedSwapsAfterListing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links, FIFOs and file identity are checked on Unix")
	}
	for name, tc := range map[string]struct {
		entry string
		swap  func(dir string) error
	}{
		"file to link": {"a.txt", func(d string) error {
			p := filepath.Join(d, "seeds", "a.txt")
			_ = os.Remove(p)
			return os.Symlink(filepath.Join("..", "other", "c.txt"), p)
		}},
		"file to fifo": {"a.txt", func(d string) error {
			p := filepath.Join(d, "seeds", "a.txt")
			_ = os.Remove(p)
			return mkfifo(p)
		}},
		"file grows": {"a.txt", func(d string) error {
			return os.WriteFile(filepath.Join(d, "seeds", "a.txt"), []byte("seeds/a.txt and more"), 0o644)
		}},
		"file rewritten in place, same size": {"a.txt", func(d string) error {
			p := filepath.Join(d, "seeds", "a.txt")
			f, err := os.OpenFile(p, os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()
			if _, err := f.WriteAt([]byte("X"), 0); err != nil {
				return err
			}
			later := time.Now().Add(2 * time.Second)
			return os.Chtimes(p, later, later)
		}},
		"file replaced": {"a.txt", func(d string) error {
			p := filepath.Join(d, "seeds", "a.txt")
			if err := os.WriteFile(p+".new", []byte("seeds/a.txx"), 0o644); err != nil {
				return err
			}
			return os.Rename(p+".new", p)
		}},
		"directory to link": {"sub", func(d string) error {
			p := filepath.Join(d, "seeds", "sub")
			if err := os.RemoveAll(p); err != nil {
				return err
			}
			return os.Symlink(filepath.Join("..", "elsewhere", "sub"), p)
		}},
		"directory to fifo": {"sub", func(d string) error {
			p := filepath.Join(d, "seeds", "sub")
			if err := os.RemoveAll(p); err != nil {
				return err
			}
			return mkfifo(p)
		}},
		"file to link to its own inode": {"a.txt", func(d string) error {
			p := filepath.Join(d, "seeds", "a.txt")
			if err := os.Rename(p, filepath.Join(d, "moved")); err != nil {
				return err
			}
			return os.Symlink(filepath.Join("..", "moved"), p)
		}},
		"directory to link to its own inode": {"sub", func(d string) error {
			p := filepath.Join(d, "seeds", "sub")
			if err := os.Rename(p, filepath.Join(d, "moved-sub")); err != nil {
				return err
			}
			return os.Symlink(filepath.Join("..", "moved-sub"), p)
		}},
		"seed root to link to its own inode": {"seeds", func(d string) error {
			p := filepath.Join(d, "seeds")
			if err := os.Rename(p, filepath.Join(d, "moved-seeds")); err != nil {
				return err
			}
			return os.Symlink("moved-seeds", p)
		}},
		"seed root to link to its own inode, at a file": {"a.txt", func(d string) error {
			p := filepath.Join(d, "seeds")
			if err := os.Rename(p, filepath.Join(d, "moved-seeds")); err != nil {
				return err
			}
			return os.Symlink("moved-seeds", p)
		}},
		"middle directory to link to its own inode, at a nested file": {"b.txt", func(d string) error {
			p := filepath.Join(d, "seeds", "sub")
			if err := os.Rename(p, filepath.Join(d, "moved-sub")); err != nil {
				return err
			}
			return os.Symlink(filepath.Join("..", "moved-sub"), p)
		}},
		"seed root to link": {"seeds", func(d string) error {
			p := filepath.Join(d, "seeds")
			if err := os.Rename(p, p+"-old"); err != nil {
				return err
			}
			return os.Symlink("elsewhere", p)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := seedTree(t)
			var setupErr error
			swapBefore(t, tc.entry, func() { setupErr = tc.swap(dir) })
			err := manifestOf(t, dir, "seeds")
			if setupErr != nil {
				t.Skip("cannot set up: ", setupErr)
			}
			wantKind(t, err, Invalid, "")
		})
	}
	t.Run("unchanged", func(t *testing.T) {
		if err := manifestOf(t, seedTree(t), "seeds"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSeedLimits(t *testing.T) {
	t.Run("entries", func(t *testing.T) {
		saved := entryLimit
		entryLimit = 2 // seeds/ holds a.txt, sub and sub/b.txt
		t.Cleanup(func() { entryLimit = saved })
		wantKind(t, manifestOf(t, seedTree(t), "seeds"), Invalid, "more than 2")
	})
	t.Run("entries at the limit", func(t *testing.T) {
		saved := entryLimit
		entryLimit = 3
		t.Cleanup(func() { entryLimit = saved })
		if err := manifestOf(t, seedTree(t), "seeds"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("bytes", func(t *testing.T) {
		saved := byteLimit
		byteLimit = int64(len("seeds/a.txt") + len("seeds/sub/b.txt"))
		t.Cleanup(func() { byteLimit = saved })
		if err := manifestOf(t, seedTree(t), "seeds"); err != nil {
			t.Fatalf("at the limit: %v", err)
		}
		byteLimit--
		wantKind(t, manifestOf(t, seedTree(t), "seeds"), Invalid, "exceed")
	})
	t.Run("sparse file over the default limit is not read", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("sparse files are not sparse by default on this platform")
		}
		dir := seedTree(t)
		f, err := os.Create(filepath.Join(dir, "seeds", "huge"))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(MaxSeedBytes + 1); err != nil {
			t.Skip(err)
		}
		_ = f.Close()
		start := time.Now()
		wantKind(t, manifestOf(t, dir, "seeds"), Invalid, "exceed")
		if time.Since(start) > 5*time.Second {
			t.Fatal("the walk read the sparse file")
		}
	})
}

// A seed root shared by several targets is read once, and every job gets
// the same manifest.
func TestSharedSeedRootReadOnce(t *testing.T) {
	dir := copyExample(t)
	editProject(t, dir, "seeds: fuzz/seeds/parse_stream", "seeds: fuzz/seeds/parse_record")
	opens := 0
	beforeOpen = func(n string) {
		if n == "simple.txt" {
			opens++
		}
	}
	t.Cleanup(func() { beforeOpen = func(string) {} })
	r, err := derive(t, dir, "linux-mutate", Options{})
	if err != nil {
		t.Fatal(err)
	}
	// parse_record and parse_stream share a root holding simple.txt;
	// render_record has its own simple.txt.
	if opens != 2 {
		t.Fatalf("simple.txt opened %d times, want 2", opens)
	}
	if string(r.Manifests["parse_record"]) != string(r.Manifests["parse_stream"]) {
		t.Fatal("jobs sharing a seed root got different manifests")
	}
}

// A directory above the seed root swapped for a link to its own inode while
// a seed is read is refused.
func TestSeedAncestorAboveRootSwapped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links and file identity are checked on Unix")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "top", "seeds"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "top", "seeds", "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	var setupErr error
	swapBefore(t, "a.txt", func() {
		top := filepath.Join(dir, "top")
		if setupErr = os.Rename(top, filepath.Join(dir, "moved-top")); setupErr == nil {
			setupErr = os.Symlink("moved-top", top)
		}
	})
	err := manifestOf(t, dir, "top/seeds")
	if setupErr != nil {
		t.Skip("cannot set up: ", setupErr)
	}
	wantKind(t, err, Invalid, "")
}

func nestedTree(t *testing.T, depth int, leaf string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "seeds")
	for i := 0; i < depth; i++ {
		p = filepath.Join(p, "d")
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, leaf), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The depth limit is inclusive: 32 directories below the seed root are
// walked, 33 are refused.
func TestSeedDepthBoundary(t *testing.T) {
	if err := manifestOf(t, nestedTree(t, maxSeedDepth, "a"), "seeds"); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
	wantKind(t, manifestOf(t, nestedTree(t, maxSeedDepth+1, "a"), "seeds"), Invalid, "deeper than")
}

// A seed path of 256 bytes is admitted and one of 257 is refused; an empty
// seed is a manifest entry of length 0.
func TestSeedPathLengthAndEmptySeed(t *testing.T) {
	for _, tc := range []struct {
		n  int
		ok bool
	}{{256, true}, {257, false}} {
		dir := t.TempDir()
		// two components, so no single name passes a file system's limit
		first := strings.Repeat("a", 128)
		second := strings.Repeat("b", tc.n-len(first)-1)
		if err := os.MkdirAll(filepath.Join(dir, "seeds", first), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "seeds", first, second), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		err := manifestOf(t, dir, "seeds")
		if tc.ok && err != nil {
			t.Fatalf("%d bytes: %v", tc.n, err)
		}
		if !tc.ok {
			wantKind(t, err, Invalid, "at most 256 bytes")
		}
	}
	dir := nestedTree(t, 0, "empty")
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	m, err := (&DirSeeds{Root: r}).Manifest("seeds")
	want := "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if err != nil || len(m.Entries) != 1 || m.Entries[0].Length != 0 || m.Entries[0].Digest != want {
		t.Fatalf("manifest %+v, %v", m, err)
	}
}

// swapAround runs before just before the named entry is opened and after
// just after, before it is described again: a swap that is undone in time
// leaves the listed entry at its path, but the opened one is different. The
// returned check fails if either step failed or did not run.
func swapAround(t *testing.T, name string, before, after func() error) func() error {
	t.Helper()
	var setupErr error
	var opened, done bool
	beforeOpen = func(n string) {
		if n == name && !opened {
			opened = true
			setupErr = before()
		}
	}
	afterOpen = func(n string) {
		if n == name && !done && setupErr == nil {
			done = true
			setupErr = after()
		}
	}
	t.Cleanup(func() { beforeOpen, afterOpen = func(string) {}, func(string) {} })
	return func() error {
		if setupErr == nil && (!opened || !done) {
			return errors.New("the swap did not run both before and after the open")
		}
		return setupErr
	}
}

// A directory replaced by another real directory is refused: on Unix a
// directory is the listed one only if it has the listed device and inode.
func TestSeedDirectoryReplacedByDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory identity is checked on Unix")
	}
	none := func() error { return nil }
	for name, tc := range map[string]struct {
		entry         string
		before, after func(dir string) error
	}{
		// With no identity check the walk would read the empty directory
		// and silently drop sub/b.txt.
		"directory, before it is opened": {"sub", func(d string) error {
			p := filepath.Join(d, "seeds", "sub")
			if err := os.Rename(p, filepath.Join(d, "moved-sub")); err != nil {
				return err
			}
			return os.Mkdir(p, 0o755)
		}, nil},
		// b.txt itself is the listed file, moved into a new directory.
		"middle directory, before a nested file is opened": {"b.txt", func(d string) error {
			p := filepath.Join(d, "seeds", "sub")
			moved := filepath.Join(d, "moved-sub")
			if err := os.Rename(p, moved); err != nil {
				return err
			}
			if err := os.Mkdir(p, 0o755); err != nil {
				return err
			}
			return os.Rename(filepath.Join(moved, "b.txt"), filepath.Join(p, "b.txt"))
		}, nil},
		// The path names the listed directory again when it is described,
		// but the one opened is the empty one.
		"directory, swapped back after it is opened": {"sub", func(d string) error {
			p := filepath.Join(d, "seeds", "sub")
			if err := os.Rename(p, filepath.Join(d, "held")); err != nil {
				return err
			}
			return os.Mkdir(p, 0o755)
		}, func(d string) error {
			p := filepath.Join(d, "seeds", "sub")
			if err := os.Remove(p); err != nil {
				return err
			}
			return os.Rename(filepath.Join(d, "held"), p)
		}},
		// A file of the same size and time, swapped back: only its
		// identity tells the opened file from the listed one.
		"file, swapped back after it is opened": {"a.txt", func(d string) error {
			p := filepath.Join(d, "seeds", "a.txt")
			listed, err := os.Stat(p)
			if err != nil {
				return err
			}
			if err := os.Rename(p, filepath.Join(d, "held")); err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte("seeds/a.txX"), 0o644); err != nil {
				return err
			}
			return os.Chtimes(p, listed.ModTime(), listed.ModTime())
		}, func(d string) error {
			p := filepath.Join(d, "seeds", "a.txt")
			if err := os.Remove(p); err != nil {
				return err
			}
			return os.Rename(filepath.Join(d, "held"), p)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := seedTree(t)
			after := none
			if tc.after != nil {
				after = func() error { return tc.after(dir) }
			}
			ran := swapAround(t, tc.entry, func() error { return tc.before(dir) }, after)
			err := manifestOf(t, dir, "seeds")
			if setupErr := ran(); setupErr != nil {
				t.Fatal("cannot set up: ", setupErr)
			}
			wantKind(t, err, Invalid, "changed while it was read")
		})
	}
}

// The file limit applies per seed root, and is unreachable while the entry
// limit is no higher; lowered alone, it is enforced.
func TestSeedFileLimit(t *testing.T) {
	saved := fileLimit
	fileLimit = 1 // seeds/ holds a.txt and sub/b.txt
	t.Cleanup(func() { fileLimit = saved })
	wantKind(t, manifestOf(t, seedTree(t), "seeds"), Invalid, "more than 1 seed files below seeds")
	fileLimit = 2
	if err := manifestOf(t, seedTree(t), "seeds"); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
}

// An unreadable seed is reported as such, not blamed on links.
func TestSeedUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs file permissions that bind the test")
	}
	for _, p := range []string{"seeds/a.txt", "seeds/sub"} {
		dir := seedTree(t)
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.Chmod(full, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(full, 0o755) })
		err := manifestOf(t, dir, "seeds")
		wantKind(t, err, Invalid, "permission denied")
		if strings.Contains(err.Error(), "link") {
			t.Errorf("%s: %v", p, err)
		}
	}
}
