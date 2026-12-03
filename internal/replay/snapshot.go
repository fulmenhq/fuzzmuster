package replay

import (
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/fulmenhq/fuzzmuster/internal/canonjson"
	"github.com/fulmenhq/fuzzmuster/internal/plan"
	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// unreadableDigest is reported for seeds that could not be read at all, by
// the walk the plan uses: a missing source, or a link or special file where
// the plan saw a file. It is the digest of a document no manifest can be, so
// it never equals a plan's manifest digest.
var unreadableDigest = mustDigest(map[string]any{"v": 0, "unreadable": true})

func mustDigest(v any) string {
	d, err := canonjson.Digest(v)
	if err != nil {
		panic(err)
	}
	return d
}

// manifestDigestIn is the digest of the seeds' manifest in the plan's
// form, read through the root r.
func manifestDigestIn(r *os.Root, s project.Seeds) (string, plan.Manifest) {
	m, err := (&plan.DirSeeds{Root: r}).Of(s)
	if err != nil {
		return unreadableDigest, plan.Manifest{}
	}
	d, err := canonjson.Digest(m)
	if err != nil {
		return unreadableDigest, plan.Manifest{}
	}
	return d, m
}

// snapshot is one job's private copy of its target's seeds.
//
// Every operation on the copy goes through handles opened before any of the
// replay's harnesses could have run: parent on the private directory, and
// root on the copy. A harness can rename the private directory or the copy
// and leave a link or a FIFO at either path; the handles stay on the
// originals, so nothing is created, changed or removed outside them and
// nothing blocks. Only dir and workDir are paths: the harness's working
// directory and messages.
type snapshot struct {
	dir     string // the snapshot root, standing in for the project root
	workDir string // the target's package directory inside it
	seeds   project.Seeds
	parent  *os.Root // the private directory; not owned
	name    string   // the copy's name in parent
	root    *os.Root // the copy
	// made and files are the directories and files the copy was made of,
	// relative to it; bounded by the seed manifest.
	made  map[string]bool
	files []string
	// dirs are the copy's own directories with their identities, recorded
	// when it was made read-only.
	dirs []snapDir
}

// errSnapshotChanged reports a copy that is not as it was made.
var errSnapshotChanged = errors.New("the seed snapshot changed before its harness ran")

// addDir records rel and every directory above it as made.
func (s *snapshot) addDir(rel string) {
	for p := filepath.Clean(rel); !s.made[p]; p = filepath.Dir(p) {
		s.made[p] = true
		if p == "." {
			return
		}
	}
}

// snapDir is one of the copy's directories: its path relative to the copy
// and its identity when recorded.
type snapDir struct {
	rel  string
	info fs.FileInfo
}

// takeSnapshot creates name in the private directory, copies into it the
// files the project's seed manifest lists, read through the project's
// handle and keeping their paths relative to the project root, and creates
// the target's package directory. It returns the digest of the seeds as
// read in the project. The caller hashes the copy with hash and removes it
// with remove.
func takeSnapshot(src, private *os.Root, name string, t project.Target) (*snapshot, string, error) {
	digest, m := manifestDigestIn(src, t.Seeds)
	if err := private.Mkdir(name, 0o700); err != nil {
		return nil, "", err
	}
	r, err := private.OpenRoot(name)
	if err != nil {
		_ = private.Remove(name)
		return nil, "", err
	}
	s := &snapshot{dir: filepath.Join(private.Name(), name), seeds: t.Seeds, parent: private, name: name, root: r,
		made: map[string]bool{}}
	s.addDir(".")
	s.workDir = filepath.Join(s.dir, filepath.FromSlash(t.Path))
	fail := func(err error) (*snapshot, string, error) {
		_ = s.remove()
		return nil, "", err
	}
	if err := r.MkdirAll(filepath.FromSlash(t.Path), 0o700); err != nil {
		return fail(err)
	}
	s.addDir(filepath.FromSlash(t.Path))
	if digest == unreadableDigest {
		return s, digest, nil
	}
	for _, e := range m.Entries {
		rel := e.Path
		if t.Seeds.Dir != "" {
			rel = path.Join(t.Seeds.Dir, e.Path)
		}
		if err := copyFile(src, rel, r, e.Length); err != nil {
			// The source changed under the copy; the copy's hash shows it.
			continue
		}
		to := filepath.FromSlash(rel)
		s.files = append(s.files, to)
		s.addDir(filepath.Dir(to))
	}
	// Seed directories that are empty still exist in the copy.
	for _, d := range append(t.Seeds.Sources, t.Seeds.Dir) {
		if d == "" {
			continue
		}
		if fi, err := src.Lstat(d); err == nil && fi.IsDir() {
			if err := r.MkdirAll(filepath.FromSlash(d), 0o700); err != nil {
				return fail(err)
			}
			s.addDir(filepath.FromSlash(d))
		}
	}
	return s, digest, nil
}

// copyFile copies one regular file of the listed length, read through the
// project root without following a final link and without blocking on a
// FIFO, to the same relative path in dst. It never reads more than length
// bytes; a file that is no longer the listed regular file is skipped, and
// the copy's hash shows it.
func copyFile(src *os.Root, rel string, dst *os.Root, length int64) error {
	in, err := src.OpenFile(rel, os.O_RDONLY|openNonblock|openNoFollow, 0)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	fi, err := in.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != length {
		return fs.ErrInvalid
	}
	// os.Root follows a link inside the root despite O_NOFOLLOW, so the
	// path, described after the open, must be the opened regular file.
	li, err := src.Lstat(rel)
	if err != nil || !li.Mode().IsRegular() || !sameKey(li, fi) {
		return fs.ErrInvalid
	}
	to := filepath.FromSlash(rel)
	if err := dst.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	out, err := dst.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(in, length))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// hash is the digest of the copy's manifest, in the plan's form, read
// through the handle on the copy, never by reopening dir, which a harness
// may have replaced with a link or a FIFO.
func (s *snapshot) hash() string {
	d, _ := manifestDigestIn(s.root, s.seeds)
	return d
}

// setReadOnly makes the copy read-only (on), or makes the copy's own
// directories writable again (off) so it can be removed.
//
// On, it runs before the job's harness and changes exactly the directories
// and files the copy was made of, as recorded when they were made, however
// deep the seeds are; it walks nothing. Each must still be what was made,
// or it fails, and the job is not run. It records the directories with
// their identities. Off, it changes only those recorded directories: a
// harness may have added any number of entries, and an entry a harness
// replaced or moved is left alone. Either way each entry is opened through
// the copy's handle without following a final link and without blocking.
func (s *snapshot) setReadOnly(on bool) error {
	if !on {
		for _, d := range s.dirs {
			_ = chmodIn(s.root, d.rel, d.info, 0o700)
		}
		return nil
	}
	s.dirs = nil
	for _, rel := range slices.Sorted(maps.Keys(s.made)) {
		info, err := s.root.Lstat(rel)
		if err != nil || !info.IsDir() {
			return errSnapshotChanged
		}
		s.dirs = append(s.dirs, snapDir{rel, info})
		if err := chmodIn(s.root, rel, info, 0o500); err != nil {
			return err
		}
	}
	for _, rel := range s.files {
		info, err := s.root.Lstat(rel)
		if err != nil || !info.Mode().IsRegular() {
			return errSnapshotChanged
		}
		if err := chmodIn(s.root, rel, info, 0o400); err != nil {
			return err
		}
	}
	return nil
}

// chmodIn changes the mode of rel in r if it is still the directory or
// regular file described by info.
func chmodIn(r *os.Root, rel string, info fs.FileInfo, mode fs.FileMode) error {
	flag := os.O_RDONLY | openNonblock | openNoFollow
	if info.IsDir() {
		flag |= openDirectory
	}
	f, err := r.OpenFile(rel, flag, 0)
	if err != nil {
		return errSnapshotChanged
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || fi.Mode().Type() != info.Mode().Type() || !sameKey(info, fi) {
		return errSnapshotChanged
	}
	return f.Chmod(mode)
}

// remove restores write permission, releases the handle on the copy and
// removes the copy from the private directory through its handle.
func (s *snapshot) remove() error {
	_ = s.setReadOnly(false)
	_ = s.root.Close()
	return s.parent.RemoveAll(s.name)
}
