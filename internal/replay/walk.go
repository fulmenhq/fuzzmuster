package replay

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	// walkBatch is how many directory entries are read at a time.
	walkBatch = 256
	// maxWalkDepth is how deep walk descends, as the planner's seed walk.
	maxWalkDepth = 32
)

// errWalkChanged reports a directory that is no longer the one listed, or
// nesting past maxWalkDepth.
var errWalkChanged = errors.New("a directory changed while it was listed")

// walk visits root and everything below it, depth first, without following
// links, and fn sees each directory before its contents. It descends as soon
// as it lists a directory, so it holds one open directory and one batch of
// at most walkBatch entries per level, never a queue of pending
// directories. Each directory is opened without blocking and without
// following a link, and must be the directory that was listed; otherwise,
// or past maxWalkDepth, walk stops with errWalkChanged. fn can stop the walk
// at any entry by returning an error.
func walk(root string, fn func(path string, d fs.DirEntry) error) error {
	fi, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if err := fn(root, fs.FileInfoToDirEntry(fi)); err != nil {
		return err
	}
	if !fi.IsDir() {
		return nil
	}
	return walkDir(root, fi, 0, fn)
}

func walkDir(dir string, listed fs.FileInfo, depth int, fn func(string, fs.DirEntry) error) error {
	if depth > maxWalkDepth {
		return errWalkChanged
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|openNonblock|openNoFollow|openDirectory, 0)
	if err != nil {
		return errWalkChanged
	}
	defer func() { _ = f.Close() }()
	if got, err := f.Stat(); err != nil || !got.IsDir() || !sameKey(listed, got) {
		return errWalkChanged
	}
	for {
		entries, rerr := f.ReadDir(walkBatch)
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			if err := fn(p, e); err != nil {
				return err
			}
			if e.IsDir() {
				info, err := e.Info()
				if err != nil {
					return errWalkChanged
				}
				if err := walkDir(p, info, depth+1, fn); err != nil {
					return err
				}
			}
		}
		if rerr != nil { // io.EOF, or a directory that cannot be read
			return nil
		}
	}
}
