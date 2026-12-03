//go:build linux || darwin

package replay

import (
	"io/fs"
	"syscall"
)

const (
	openNonblock  = syscall.O_NONBLOCK
	openNoFollow  = syscall.O_NOFOLLOW
	openDirectory = syscall.O_DIRECTORY
)

// fileKey identifies a file by device and inode.
type fileKey struct{ dev, ino uint64 }

func keyOf(fi fs.FileInfo) (fileKey, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileKey{}, false
	}
	return fileKey{uint64(st.Dev), uint64(st.Ino)}, true //nolint:unconvert // Dev is int32 on darwin
}

// sameKey reports whether two descriptions are of the same file.
func sameKey(a, b fs.FileInfo) bool {
	ka, ok1 := keyOf(a)
	kb, ok2 := keyOf(b)
	return ok1 && ok2 && ka == kb
}
