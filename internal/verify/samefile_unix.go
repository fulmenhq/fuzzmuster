//go:build unix

package verify

import (
	"io/fs"
	"syscall"
)

const openNonblock = syscall.O_NONBLOCK

// sameFile compares device and inode when both infos come from the
// operating system; other file systems (tests) fall back to size and time,
// which openListed already compares.
func sameFile(a, b fs.FileInfo) bool {
	sa, ok1 := a.Sys().(*syscall.Stat_t)
	sb, ok2 := b.Sys().(*syscall.Stat_t)
	if !ok1 || !ok2 {
		return a.Sys() == nil && b.Sys() == nil
	}
	return sa.Dev == sb.Dev && sa.Ino == sb.Ino
}
