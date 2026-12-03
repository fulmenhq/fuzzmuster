package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// Seed walk limits.
const (
	MaxSeedFiles   = 100000  // seed-manifest.schema.json maxItems
	MaxSeedEntries = 100000  // files and directories visited, per plan
	MaxSeedBytes   = 1 << 30 // seed bytes read, per plan
	maxSeedDepth   = 32
	readDirBatch   = 256
)

// The limits in force; tests lower them.
var (
	fileLimit        = MaxSeedFiles
	entryLimit       = MaxSeedEntries
	byteLimit  int64 = MaxSeedBytes
)

// relPath is common.schema.json#/$defs/relPath: forward slashes, no
// segment starting with a dot, at most 256 bytes.
var relPath = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*(/[A-Za-z0-9_-][A-Za-z0-9._-]*)*$`)

// Manifest is a seed manifest (seed-manifest.schema.json).
type Manifest struct {
	V       int     `json:"v"`
	Entries []Entry `json:"entries"`
}

// Entry is one seed file.
type Entry struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
	Length int64  `json:"length"`
}

// SeedReader builds the manifest of a target's seeds.
type SeedReader interface {
	Of(s project.Seeds) (Manifest, error)
}

// DirSeeds reads seed roots below a project root, confined to it. A seed
// root shared by several targets is read once, so they all get the same
// manifest.
type DirSeeds struct {
	Root *os.Root

	read    map[string]Manifest
	entries int
	bytes   int64
}

// Manifest walks one seed root. The root and every directory on the way to
// it must be real directories; every entry below it must be a directory or
// a regular file. Links and special files are refused, not skipped.
//
// Every directory and file is opened through the project root by its path,
// without following a final link, without blocking on a FIFO and, for a
// directory, only if it is one. The opened object must be the entry its
// parent's listing named, so a swap anywhere on the path is refused.
func (d *DirSeeds) Manifest(root string) (Manifest, error) {
	m := Manifest{V: 0, Entries: []Entry{}}
	if root == "" {
		return m, nil
	}
	if done, ok := d.read[root]; ok {
		return done, nil
	}
	parts := strings.Split(root, "/")
	var info fs.FileInfo
	var chain []listedDir // the directories from the project root to the seed root
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		var err error
		info, err = d.Root.Lstat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return m, &Error{MissingSeedDir, "seed directory " + root + " does not exist"}
		case err != nil:
			return m, invalid("seed directory %s: %v", root, pathErr(err))
		case !info.IsDir():
			return m, invalid("seed directory %s: %s is not a directory (links are refused)", root, p)
		}
		chain = append(chain, listedDir{p, info})
	}
	dir, err := d.openDir(root, parts[len(parts)-1], info, chain[:len(chain)-1])
	if err != nil {
		return m, invalid("seed directory %s: %v", root, err)
	}
	defer func() { _ = dir.Close() }()
	if err := d.walk(dir, root, "", 0, chain, &m); err != nil {
		return m, err
	}
	sort.Slice(m.Entries, func(i, j int) bool { return m.Entries[i].Path < m.Entries[j].Path })
	if d.read == nil {
		d.read = map[string]Manifest{}
	}
	d.read[root] = m
	return m, nil
}

// Of builds the manifest of a target's seeds: Manifest for one directory,
// Sources for a list.
func (d *DirSeeds) Of(s project.Seeds) (Manifest, error) {
	if s.Sources != nil {
		return d.Sources(s.Sources)
	}
	return d.Manifest(s.Dir)
}

// Sources builds one manifest over a list of seed files and directories,
// each relative to the project root, with the rules Manifest applies. Entry
// paths are relative to the project root. The project file refuses a source
// inside another, so no file is listed twice.
func (d *DirSeeds) Sources(sources []string) (Manifest, error) {
	m := Manifest{V: 0, Entries: []Entry{}}
	type resolved struct {
		src   string
		parts []string
		chain []listedDir // the project root's children down to the source itself
	}
	var all []resolved
	for _, src := range sources {
		parts := strings.Split(src, "/")
		var chain []listedDir
		for i := range parts {
			p := strings.Join(parts[:i+1], "/")
			info, err := d.Root.Lstat(p)
			last := i == len(parts)-1
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return m, &Error{MissingSeedDir, "seed source " + src + " does not exist"}
			case err != nil:
				return m, invalid("seed source %s: %v", src, pathErr(err))
			case last && info.Mode().IsRegular():
			case !info.IsDir():
				return m, invalid("seed source %s: %s is not a directory or regular file (links are refused)", src, p)
			}
			chain = append(chain, listedDir{p, info})
		}
		all = append(all, resolved{src, parts, chain})
	}
	// The project file compares sources as strings. On a file system that
	// folds case, or through a hard link, two different strings can name
	// one file, so sources are compared again by identity: none may be
	// another, or lie inside another.
	for _, a := range all {
		top := a.chain[len(a.chain)-1].info
		for _, b := range all {
			if a.src == b.src {
				continue
			}
			for k, l := range b.chain {
				if os.SameFile(top, l.info) {
					if k == len(b.chain)-1 {
						return m, invalid("seed source %s is the same file as seed source %s", b.src, a.src)
					}
					return m, invalid("seed source %s is inside seed source %s", b.src, a.src)
				}
			}
		}
	}
	for _, r := range all {
		src, parts, chain := r.src, r.parts, r.chain
		info := chain[len(chain)-1].info
		if info.Mode().IsRegular() {
			if d.entries++; d.entries > entryLimit {
				return m, invalid("more than %d seed files and directories, the limit per plan", entryLimit)
			}
			if len(m.Entries) == fileLimit {
				return m, invalid("more than %d seed files", fileLimit)
			}
			if info.Size() < 0 || info.Size() > byteLimit-d.bytes {
				return m, invalid("seeds exceed %d bytes, the limit per plan", byteLimit)
			}
			d.bytes += info.Size()
			e, err := d.hashSeed(src, parts[len(parts)-1], src, info, chain[:len(chain)-1])
			if err != nil {
				return m, err
			}
			m.Entries = append(m.Entries, e)
			continue
		}
		dir, err := d.openDir(src, parts[len(parts)-1], info, chain[:len(chain)-1])
		if err != nil {
			return m, invalid("seed source %s: %v", src, err)
		}
		sub := Manifest{V: 0, Entries: []Entry{}}
		err = d.walk(dir, src, "", 0, chain, &sub)
		_ = dir.Close()
		if err != nil {
			return m, err
		}
		for _, e := range sub.Entries {
			e.Path = src + "/" + e.Path
			if len(e.Path) > 256 {
				return m, invalid("seed %s: paths are at most 256 bytes", quote(e.Path))
			}
			if len(m.Entries) == fileLimit {
				return m, invalid("more than %d seed files", fileLimit)
			}
			m.Entries = append(m.Entries, e)
		}
	}
	sort.Slice(m.Entries, func(i, j int) bool { return m.Entries[i].Path < m.Entries[j].Path })
	return m, nil
}

// listedDir is a directory on the way to an entry, as it was listed.
type listedDir struct {
	path string
	info fs.FileInfo
}

// openDir opens the directory at path (relative to the project root) and
// checks it is the directory listed, below the listed ancestors.
func (d *DirSeeds) openDir(path, name string, listed fs.FileInfo, ancestors []listedDir) (*os.File, error) {
	beforeOpen(name)
	f, err := d.Root.OpenFile(path, os.O_RDONLY|openNonblock|openNoFollow|openDirectory, 0)
	if err != nil {
		return nil, pathErr(err)
	}
	afterOpen(name)
	info, err := f.Stat()
	if err != nil || !info.IsDir() || !sameDir(listed, info) || !d.stillListed(path, listed, true, ancestors) {
		_ = f.Close()
		return nil, fmt.Errorf("%s changed while it was read", name)
	}
	return f, nil
}

// stillListed describes path and every directory on the way to it again,
// without following a final link, after path was opened: each must still be
// the listed entry, of the listed kind, and none a link. The open may follow
// a link that is swapped in and out again between the two; that only ever
// yields the listed object under its listed names.
func (d *DirSeeds) stillListed(path string, listed fs.FileInfo, dir bool, ancestors []listedDir) bool {
	for _, a := range ancestors {
		li, err := d.Root.Lstat(a.path)
		if err != nil || li.Mode()&fs.ModeSymlink != 0 || !li.IsDir() || !sameDir(a.info, li) {
			return false
		}
	}
	li, err := d.Root.Lstat(path)
	same := sameFile
	if dir {
		same = sameDir
	}
	if err != nil || li.Mode()&fs.ModeSymlink != 0 || li.IsDir() != dir || !same(listed, li) {
		return false
	}
	return dir || li.Mode().IsRegular()
}

// walk lists the open directory f, the seed directory rel below seedRoot,
// in batches.
func (d *DirSeeds) walk(f *os.File, seedRoot, rel string, depth int, chain []listedDir, m *Manifest) error {
	if depth > maxSeedDepth {
		return invalid("seeds nest deeper than %d directories", maxSeedDepth)
	}
	for {
		batch, err := f.ReadDir(readDirBatch)
		for _, e := range batch {
			if err := d.visit(seedRoot, rel, depth, e, chain, m); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) || (err == nil && len(batch) == 0) {
			return nil
		}
		if err != nil {
			return invalid("seed directory %s: %v", join(seedRoot, rel), pathErr(err))
		}
	}
}

func (d *DirSeeds) visit(seedRoot, rel string, depth int, e fs.DirEntry, chain []listedDir, m *Manifest) error {
	if d.entries++; d.entries > entryLimit {
		return invalid("more than %d seed files and directories, the limit per plan", entryLimit)
	}
	p := join(rel, e.Name())
	if len(p) > 256 || !relPath.MatchString(p) {
		return invalid("seed %s: names must use letters, digits, '.', '_' or '-', must not start with '.', and paths are at most 256 bytes", quote(p))
	}
	info, err := e.Info()
	if err != nil {
		return invalid("seed %s changed while it was read", p)
	}
	full := join(seedRoot, p)
	switch {
	case info.IsDir():
		child, err := d.openDir(full, e.Name(), info, chain)
		if err != nil {
			return invalid("seed %s: %v", p, err)
		}
		defer func() { _ = child.Close() }()
		return d.walk(child, seedRoot, p, depth+1, append(chain[:len(chain):len(chain)], listedDir{full, info}), m)
	case info.Mode().IsRegular():
		// Unreachable while the entry limit is no higher; kept so a
		// manifest always fits its schema.
		if len(m.Entries) == fileLimit {
			return invalid("more than %d seed files below %s", fileLimit, seedRoot)
		}
		// Compared before adding, so no listed size can overflow the count.
		if info.Size() < 0 || info.Size() > byteLimit-d.bytes {
			return invalid("seeds exceed %d bytes, the limit per plan", byteLimit)
		}
		d.bytes += info.Size()
		entry, err := d.hashSeed(full, e.Name(), p, info, chain)
		if err != nil {
			return err
		}
		m.Entries = append(m.Entries, entry)
		return nil
	}
	return invalid("seed %s is not a regular file or directory (links and special files are refused)", p)
}

// hashSeed reads a seed listed as a regular file, without blocking on a
// FIFO, and reads no more than its listed size. The opened file, and the
// path described again afterwards, must be the listed one.
func (d *DirSeeds) hashSeed(full, name, p string, listed fs.FileInfo, ancestors []listedDir) (Entry, error) {
	beforeOpen(name)
	f, err := d.Root.OpenFile(full, os.O_RDONLY|openNonblock|openNoFollow, 0)
	if err != nil {
		return Entry{}, invalid("seed %s: %v", p, pathErr(err))
	}
	afterOpen(name)
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != listed.Size() || !info.ModTime().Equal(listed.ModTime()) ||
		!sameFile(listed, info) || !d.stillListed(full, listed, false, ancestors) {
		return Entry{}, invalid("seed %s changed while it was read", p)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, listed.Size()))
	if err != nil {
		return Entry{}, invalid("seed %s: %v", p, pathErr(err))
	}
	// Never read past the listed size; a file that grew, shrank or was
	// rewritten in place while it was read is not the listed file.
	after, err := f.Stat()
	if n != listed.Size() || err != nil || after.Size() != listed.Size() || !after.ModTime().Equal(listed.ModTime()) {
		return Entry{}, invalid("seed %s changed while it was read", p)
	}
	return Entry{Path: p, Digest: "sha256:" + hex.EncodeToString(h.Sum(nil)), Length: n}, nil
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	return path.Join(a, b)
}

// beforeOpen and afterOpen are test hooks run just before a listed entry
// is opened and just after, before it is described again.
var (
	beforeOpen = func(string) {}
	afterOpen  = func(string) {}
)

// pathErr drops the path from an operating-system error; messages name the
// seed themselves.
func pathErr(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
