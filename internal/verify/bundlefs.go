package verify

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strings"
)

// Input limits. A bundle over any of them is bundle_invalid; a single record
// file over its limit is record_invalid.
const (
	MaxBundleJSONBytes = 16 << 20 // bundle.json
	MaxRecordBytes     = 16 << 20 // each records/<hex>.json
	MaxPlanBytes       = 16 << 20 // the trusted plan
	MaxRecordFiles     = 10000    // record-collection/v0 members maxItems
	MaxBodyFiles       = 100000
	MaxBundleBytes     = 4 << 30 // every admitted file together, as listed
	maxTopEntries      = 3       // bundle.json, records, bodies
)

var (
	recordName = regexp.MustCompile(`^[0-9a-f]{64}\.json$`)
	bodyName   = regexp.MustCompile(`^[0-9a-f]{64}$`)

	errTooLarge = errors.New("file exceeds its size limit")
	// errChanged means a file is no longer the one the listing admitted: a
	// different file, a different size or not a regular file. The whole
	// bundle is then bundle_invalid.
	errChanged = errors.New("bundle changed while it was read")
)

// DirFS opens a bundle directory for Verify. Files are opened without
// blocking (a FIFO swapped in after listing cannot stall the verifier) and
// stay confined to the root.
func DirFS(root *os.Root) fs.FS { return rootFS{root} }

type rootFS struct{ root *os.Root }

// Lstat describes name itself; a final symbolic link is not followed.
func (r rootFS) Lstat(name string) (fs.FileInfo, error) { return r.root.Lstat(name) }

// lstatFS is a file system that can describe a path without following a
// final link. Only DirFS provides it; in-memory test file systems have no
// links.
type lstatFS interface {
	Lstat(name string) (fs.FileInfo, error)
}

func (r rootFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	return r.root.OpenFile(name, os.O_RDONLY|openNonblock, 0)
}

// inventory is what a bundle directory admits: bundle.json, records named by
// their digest hex and bodies named by their byte digest hex, all regular
// files. The listing's file information is kept, and every later read must
// find the same file with the same size.
type inventory struct {
	dirs    map[string]fs.FileInfo // "records", "bodies" -> listing
	bundle  fs.FileInfo
	records map[string]fs.FileInfo // digest hex -> listing
	bodies  map[string]fs.FileInfo // digest hex -> listing
}

// scan lists the bundle without following any link, reading each directory
// in bounded batches. It returns an error describing the first entry that is
// not admitted.
func scan(fsys fs.FS) (inventory, error) {
	inv := inventory{dirs: map[string]fs.FileInfo{}, records: map[string]fs.FileInfo{}, bodies: map[string]fs.FileInfo{}}
	top, err := listDir(fsys, ".", maxTopEntries)
	if err != nil {
		return inv, err
	}
	var total int64
	for _, e := range top {
		switch {
		case e.Name() == "bundle.json" && e.Type().IsRegular():
			info, err := regularInfo(e)
			if err != nil {
				return inv, err
			}
			inv.bundle = info
			total += info.Size()
		case e.Name() == "records" && e.Type().IsDir():
			if inv.dirs["records"], err = e.Info(); err != nil {
				return inv, err
			}
			n, err := scanDir(fsys, "records", recordName, MaxRecordFiles, inv.records, len(".json"))
			if err != nil {
				return inv, err
			}
			total += n
		case e.Name() == "bodies" && e.Type().IsDir():
			if inv.dirs["bodies"], err = e.Info(); err != nil {
				return inv, err
			}
			n, err := scanDir(fsys, "bodies", bodyName, MaxBodyFiles, inv.bodies, 0)
			if err != nil {
				return inv, err
			}
			total += n
		default:
			return inv, fmt.Errorf("entry %q is not admitted", e.Name())
		}
		if total > MaxBundleBytes {
			return inv, fmt.Errorf("bundle exceeds %d bytes", int64(MaxBundleBytes))
		}
	}
	if inv.bundle == nil {
		return inv, errors.New("bundle.json is missing")
	}
	return inv, nil
}

// listDir reads at most max entries of a directory, in batches, and refuses
// a directory with more. Entries are sorted by name.
func listDir(fsys fs.FS, dir string, max int) ([]fs.DirEntry, error) {
	f, err := fsys.Open(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	rd, ok := f.(fs.ReadDirFile)
	if !ok {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	var out []fs.DirEntry
	for {
		batch, err := rd.ReadDir(min(1024, max+1-len(out)))
		out = append(out, batch...)
		if len(out) > max {
			return nil, fmt.Errorf("%s holds more than %d entries", dir, max)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}

func scanDir(fsys fs.FS, dir string, name *regexp.Regexp, max int, into map[string]fs.FileInfo, suffix int) (int64, error) {
	entries, err := listDir(fsys, dir, max)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, e := range entries {
		if !e.Type().IsRegular() || !name.MatchString(e.Name()) {
			return 0, fmt.Errorf("entry %s/%s is not admitted", dir, e.Name())
		}
		info, err := regularInfo(e)
		if err != nil {
			return 0, err
		}
		into[e.Name()[:len(e.Name())-suffix]] = info
		total += info.Size()
		if total > MaxBundleBytes {
			return 0, fmt.Errorf("bundle exceeds %d bytes", int64(MaxBundleBytes))
		}
	}
	return total, nil
}

func regularInfo(e fs.DirEntry) (fs.FileInfo, error) {
	info, err := e.Info()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("entry %q is not a regular file", e.Name())
	}
	return info, nil
}

// openListed opens a file the listing admitted and refuses it, with
// errChanged, unless it is still a regular file and the same file (where the
// platform can tell) with the same size and modification time. Any failure
// to open a listed file is errChanged too: the listing saw a regular file
// there, so a file that is now missing, a link out of the root, a link loop
// or a file that cannot be opened is no longer the file it admitted.
//
// The open follows links inside the root, so afterwards the path itself and
// its directory are described without following a final link and must still
// be the listed regular file and the listed directory. A link put in place
// and removed again between the two only ever yields the listed bytes under
// the listed names, which is the bundle as listed.
func (inv inventory) openListed(fsys fs.FS, path string, listed fs.FileInfo) (fs.File, error) {
	f, err := fsys.Open(path)
	if err != nil {
		return nil, errChanged
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != listed.Size() ||
		!info.ModTime().Equal(listed.ModTime()) || !sameFile(listed, info) || !inv.pathUnchanged(fsys, path, listed) {
		_ = f.Close()
		return nil, errChanged
	}
	return f, nil
}

// pathUnchanged checks, without following a final link, that path and its
// directory are still the listed entries.
func (inv inventory) pathUnchanged(fsys fs.FS, path string, listed fs.FileInfo) bool {
	lf, ok := fsys.(lstatFS)
	if !ok {
		return true
	}
	li, err := lf.Lstat(path)
	if err != nil || !li.Mode().IsRegular() || li.Size() != listed.Size() || !sameFile(listed, li) {
		return false
	}
	dir, _, nested := strings.Cut(path, "/")
	if !nested {
		return true
	}
	di, err := lf.Lstat(dir)
	return err == nil && di.IsDir() && inv.dirs[dir] != nil && sameFile(inv.dirs[dir], di)
}

// unchanged re-reads the open file's metadata after reading: a file that
// grew, shrank or was touched while it was read is not the listed file.
func unchanged(f fs.File, listed fs.FileInfo) bool {
	info, err := f.Stat()
	return err == nil && info.Size() == listed.Size() && info.ModTime().Equal(listed.ModTime())
}

// readListed reads a listed file whose listed size is at most max. It never
// reads past the listed size.
func (inv inventory) readListed(fsys fs.FS, path string, listed fs.FileInfo, max int64) ([]byte, error) {
	if listed.Size() > max {
		return nil, errTooLarge
	}
	f, err := inv.openListed(fsys, path, listed)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, listed.Size()))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != listed.Size() || !unchanged(f, listed) {
		return nil, errChanged
	}
	return data, nil
}

// hashListed streams a listed body through SHA-256, reading at most its
// listed size, and returns its byte digest.
func (inv inventory) hashListed(fsys fs.FS, path string, listed fs.FileInfo) (string, error) {
	f, err := inv.openListed(fsys, path, listed)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, listed.Size()))
	if err != nil {
		return "", err
	}
	if n != listed.Size() || !unchanged(f, listed) {
		return "", errChanged
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}
