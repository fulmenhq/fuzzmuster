//go:build linux || darwin

package replay

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// A seed replaced by a FIFO, a link or a larger file is skipped without
// blocking and without reading past the listed length.
func TestCopyFileRefusesSwaps(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "big"), make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "real"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	out := privateRoot(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, name := range []string{"fifo", "big", "link"} {
			if err := copyFile(root, name, out, 1); err == nil {
				t.Errorf("%s was copied", name)
			}
			if _, err := out.Lstat(name); err == nil {
				t.Errorf("%s left a copy", name)
			}
		}
		if err := copyFile(root, "real", out, 1); err != nil {
			t.Errorf("listed file: %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("copyFile blocked")
	}
}

// bareSnapshot is an empty snapshot in a new private directory, as
// takeSnapshot makes one, for tests that fill the copy themselves.
func bareSnapshot(t *testing.T, pkg string) *snapshot {
	t.Helper()
	s, _, err := takeSnapshot(projectRoot(t, t.TempDir()), privateRoot(t), "snapshot-0", project.Target{Path: pkg})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Restoring permissions never follows a link the harness left in the copy.
func TestSetReadOnlyIgnoresLinks(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	s := bareSnapshot(t, ".")
	if err := os.Symlink(outside, filepath.Join(s.dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := s.setReadOnly(true); err != nil {
		t.Fatal(err)
	}
	_ = s.setReadOnly(false)
	if fi, err := os.Stat(outside); err != nil || fi.Mode().Perm() != 0o640 {
		t.Fatalf("outside file mode changed: %v %v", fi.Mode(), err)
	}
	if err := s.remove(); err != nil {
		t.Fatal(err)
	}
}

// A listed directory replaced by a FIFO or a link is refused without
// blocking or following it; so is nesting past the depth limit.
func TestWalkDirSwaps(t *testing.T) {
	base := t.TempDir()
	d := filepath.Join(base, "d")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	listed, err := os.Lstat(d)
	if err != nil {
		t.Fatal(err)
	}
	nop := func(string, fs.DirEntry) error { return nil }
	// The listed directory is kept aside for the whole test, so no
	// replacement can reuse its inode; each is made beside d and renamed
	// over it.
	if err := os.Rename(d, filepath.Join(base, "listed")); err != nil {
		t.Fatal(err)
	}
	repl := filepath.Join(base, "r")
	swap := func(name string, replace func() error) {
		t.Helper()
		if err := replace(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(d); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if err := os.Rename(repl, d); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- walkDir(d, listed, 0, nop) }()
		select {
		case err := <-done:
			if !errors.Is(err, errWalkChanged) {
				t.Fatalf("%s: %v", name, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: walkDir blocked", name)
		}
	}
	swap("fifo", func() error { return syscall.Mkfifo(repl, 0o600) })
	other := t.TempDir()
	swap("link", func() error { return os.Symlink(other, repl) })
	swap("new directory", func() error { return os.Mkdir(repl, 0o700) })

	deep := t.TempDir()
	p := deep
	for range maxWalkDepth + 2 {
		p = filepath.Join(p, "n")
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := walk(deep, nop); !errors.Is(err, errWalkChanged) {
		t.Fatalf("depth: %v", err)
	}
}

// Cleanup does not walk what a harness added: it restores the copy's own
// directories and removes the rest with the copy.
func TestSnapshotCleanupIgnoresHarnessTree(t *testing.T) {
	s := bareSnapshot(t, "p")
	if err := s.setReadOnly(true); err != nil {
		t.Fatal(err)
	}
	// A harness restores write permission and adds a wide tree.
	if err := os.Chmod(s.workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 2000 {
		if err := os.Mkdir(filepath.Join(s.workDir, strconv.Itoa(i)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(s.workDir, 0o500); err != nil {
		t.Fatal(err)
	}
	if len(s.dirs) != 2 {
		t.Fatalf("recorded %v", s.dirs)
	}
	if err := s.remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Fatal("copy not removed")
	}
}

func mode(t *testing.T, p string) fs.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// A harness that moves the copy aside and leaves a link or a FIFO at its
// path neither redirects cleanup's permission changes nor blocks the hash:
// both go through the handle taken when the copy was made. A recorded
// directory replaced by another is left alone.
func TestSnapshotRootReplaced(t *testing.T) {
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, "p", "testdata", "seeds"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "p", "testdata", "seeds", "a"), []byte("seed"), 0o644); err != nil {
		t.Fatal(err)
	}
	priv := privateRoot(t)
	base := priv.Name()
	dir := filepath.Join(base, "snapshot-0")
	s, source, err := takeSnapshot(projectRoot(t, proj), priv, "snapshot-0", project.Target{Path: "p", Seeds: project.Seeds{Dir: "p/testdata/seeds"}})
	if err != nil {
		t.Fatal(err)
	}
	before := s.hash()
	if before != source || before == unreadableDigest {
		t.Fatalf("copy %s, project %s", before, source)
	}
	if err := s.setReadOnly(true); err != nil {
		t.Fatal(err)
	}

	// The harness moves the copy aside, replaces a recorded directory
	// inside it, and leaves a link to a look-alike tree at the copy's path.
	// It owns the copy, so it can make it writable to move it (macOS
	// requires that) and make it read-only again.
	moved := filepath.Join(base, "moved")
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(moved, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(moved, "p"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(moved, "p", "testdata"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(moved, "p", "testdata"), filepath.Join(moved, "p", "aside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(moved, "p", "testdata"), 0o750); err != nil {
		t.Fatal(err)
	}
	ext := t.TempDir()
	for _, d := range []string{"p/testdata/seeds", "p/aside"} {
		if err := os.MkdirAll(filepath.Join(ext, d), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"", "p", "p/testdata", "p/testdata/seeds"} {
		if err := os.Chmod(filepath.Join(ext, d), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(ext, dir); err != nil {
		t.Fatal(err)
	}
	if s.hash() == before {
		t.Fatal("hash missed the replaced seed directory")
	}
	_ = s.setReadOnly(false)
	for _, d := range []string{"", "p", "p/testdata", "p/testdata/seeds"} {
		if m := mode(t, filepath.Join(ext, d)); m != 0o750 {
			t.Fatalf("outside %q changed to %v", d, m)
		}
	}
	if m := mode(t, filepath.Join(moved, "p", "testdata")); m != 0o750 {
		t.Fatalf("replacement directory changed to %v", m)
	}
	for _, d := range []string{"", "p"} {
		if m := mode(t, filepath.Join(moved, d)); m != 0o700 {
			t.Fatalf("copy %q left %v", d, m)
		}
	}

	// A FIFO at the copy's path does not block the hash.
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(dir, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- s.hash() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("hash blocked on a FIFO at the copy's path")
	}
	if err := s.remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("the FIFO was not removed")
	}
	// The directory the harness moved was never recorded under its new
	// name; the test restores it so the temporary directory can go.
	for _, d := range []string{"p/aside/seeds", "p/aside"} {
		if err := os.Chmod(filepath.Join(moved, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// A harness that moves the private directory aside and leaves a link to a
// look-alike tree, then a FIFO, at its path redirects nothing: the job's
// copy is removed from the original, the look-alike survives, the next
// job's copy is made in the original, and nothing blocks.
func TestSnapshotPrivateReplaced(t *testing.T) {
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, "p", "seeds"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "p", "seeds", "a"), []byte("seed"), 0o644); err != nil {
		t.Fatal(err)
	}
	tg := project.Target{Path: "p", Seeds: project.Seeds{Dir: "p/seeds"}}
	priv := privateRoot(t)
	base := priv.Name()
	moved := base + ".moved"

	s, _, err := takeSnapshot(projectRoot(t, proj), priv, "snapshot-0", tg)
	if err != nil {
		t.Fatal(err)
	}
	before := s.hash()
	if err := s.setReadOnly(true); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(base, moved); err != nil {
		t.Fatal(err)
	}
	ext := t.TempDir()
	keep := filepath.Join(ext, "snapshot-0", "p", "keep")
	if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ext, base); err != nil {
		t.Fatal(err)
	}
	if s.hash() != before {
		t.Fatal("the copy's hash changed")
	}
	if err := s.remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("removal reached through the link: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(moved, "snapshot-0")); !os.IsNotExist(err) {
		t.Fatalf("the copy was not removed: %v", err)
	}

	s, _, err = takeSnapshot(projectRoot(t, proj), priv, "snapshot-1", tg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(ext, "snapshot-1")); !os.IsNotExist(err) {
		t.Fatal("the next copy was made through the link")
	}
	if _, err := os.Lstat(filepath.Join(moved, "snapshot-1", "p", "seeds", "a")); err != nil {
		t.Fatalf("the next copy is not in the private directory: %v", err)
	}
	if err := s.setReadOnly(true); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(base); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(base, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		if s.hash() != before {
			done <- errors.New("the copy's hash changed")
			return
		}
		done <- s.remove()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("blocked on a FIFO at the private directory's path")
	}
	if _, err := os.Lstat(filepath.Join(moved, "snapshot-1")); !os.IsNotExist(err) {
		t.Fatalf("the next copy was not removed: %v", err)
	}
}

// Seeds at the planner's depth limit, below a seed directory and a package
// path, are all made read-only: the copy's own entries are changed as
// recorded, with no walk and so no depth limit of its own.
func TestSnapshotReadOnlyAtDepthLimit(t *testing.T) {
	proj := t.TempDir()
	deep := filepath.Join(proj, "pkg", "sub", "seeds")
	for range 32 { // the planner's maxSeedDepth, admitted
		deep = filepath.Join(deep, "d")
	}
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(deep, "a"), filepath.Join(proj, "pkg", "sub", "seeds", "top")} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, source, err := takeSnapshot(projectRoot(t, proj), privateRoot(t), "snapshot-0",
		project.Target{Path: "pkg/sub", Seeds: project.Seeds{Dir: "pkg/sub/seeds"}})
	if err != nil {
		t.Fatal(err)
	}
	if source == unreadableDigest || s.hash() != source {
		t.Fatalf("copy %s, project %s", s.hash(), source)
	}
	if err := s.setReadOnly(true); err != nil {
		t.Fatal(err)
	}
	files, dirs := 0, 0
	err = filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		want := fs.FileMode(0o400)
		if d.IsDir() {
			want, dirs = 0o500, dirs+1
		} else {
			files++
		}
		if m := mode(t, p); m != want {
			t.Errorf("%s is %v, want %v", p, m, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files != 2 || dirs != 3+1+32 { // ., pkg, pkg/sub; seeds; 32 d
		t.Fatalf("%d files, %d directories", files, dirs)
	}
	if err := s.remove(); err != nil {
		t.Fatal(err)
	}
}

// A copy changed before its harness runs is refused, not half read-only.
func TestSnapshotReadOnlyRefusesChangedCopy(t *testing.T) {
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, "p", "seeds"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "p", "seeds", "a"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, _, err := takeSnapshot(projectRoot(t, proj), privateRoot(t), "snapshot-0",
		project.Target{Path: "p", Seeds: project.Seeds{Dir: "p/seeds"}})
	if err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(s.dir, "p", "seeds", "a")
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", a); err != nil {
		t.Fatal(err)
	}
	if err := s.setReadOnly(true); !errors.Is(err, errSnapshotChanged) {
		t.Fatalf("err = %v", err)
	}
	if err := s.remove(); err != nil {
		t.Fatal(err)
	}
}

// A FIFO left at the project directory's path after a job does not block
// the next job's snapshot: seeds are read through the project's handle.
func TestSnapshotProjectReplaced(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(filepath.Join(proj, "p", "seeds"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "p", "seeds", "a"), []byte("seed"), 0o644); err != nil {
		t.Fatal(err)
	}
	tg := project.Target{Path: "p", Seeds: project.Seeds{Dir: "p/seeds"}}
	src, priv := projectRoot(t, proj), privateRoot(t)
	s, want, err := takeSnapshot(src, priv, "snapshot-0", tg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.remove(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(proj, proj+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(proj, 0o600); err != nil {
		t.Fatal(err)
	}
	type res struct {
		s      *snapshot
		source string
		err    error
	}
	done := make(chan res, 1)
	go func() {
		s, source, err := takeSnapshot(src, priv, "snapshot-1", tg)
		done <- res{s, source, err}
	}()
	select {
	case r := <-done:
		if r.err != nil || r.source != want || r.s.hash() != want {
			t.Fatalf("%v: source %s, want %s", r.err, r.source, want)
		}
		_ = r.s.remove()
	case <-time.After(10 * time.Second):
		t.Fatal("blocked on a FIFO at the project directory's path")
	}
}
