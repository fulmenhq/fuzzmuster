//go:build unix

package discover

import (
	"io/fs"
	"syscall"
)

// openFlags keep a FIFO swapped in for a listed file from blocking the open.
// os.Root resolves links itself, so a swap for a link is caught by sameFile.
const openFlags = syscall.O_NONBLOCK

// sameFile compares device and inode, as the plan's seed walk does.
func sameFile(a, b fs.FileInfo) bool {
	sa, ok1 := a.Sys().(*syscall.Stat_t)
	sb, ok2 := b.Sys().(*syscall.Stat_t)
	return ok1 && ok2 && sa.Dev == sb.Dev && sa.Ino == sb.Ino
}
