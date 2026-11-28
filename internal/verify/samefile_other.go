//go:build !unix

package verify

import "io/fs"

const openNonblock = 0

// sameFile cannot compare file identity from a directory listing on this
// platform; openListed still requires a regular file with the listed size
// and modification time, and reads no more than the listed size.
func sameFile(a, b fs.FileInfo) bool { return true }
