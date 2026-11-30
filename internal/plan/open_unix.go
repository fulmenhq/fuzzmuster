//go:build unix

package plan

import (
	"io/fs"
	"syscall"
)

// openNonblock keeps a FIFO swapped in for a seed from blocking the open
// before its type is checked; openNoFollow refuses a seed swapped for a
// link.
const (
	openNonblock  = syscall.O_NONBLOCK
	openNoFollow  = syscall.O_NOFOLLOW
	openDirectory = syscall.O_DIRECTORY
)

// sameFile compares device and inode.
func sameFile(a, b fs.FileInfo) bool {
	sa, ok1 := a.Sys().(*syscall.Stat_t)
	sb, ok2 := b.Sys().(*syscall.Stat_t)
	return ok1 && ok2 && sa.Dev == sb.Dev && sa.Ino == sb.Ino
}

// sameDir compares device and inode, as for files.
func sameDir(a, b fs.FileInfo) bool { return sameFile(a, b) }
