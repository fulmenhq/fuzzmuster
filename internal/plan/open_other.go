//go:build !unix

package plan

import "io/fs"

const (
	openNonblock  = 0
	openNoFollow  = 0
	openDirectory = 0
)

// sameFile cannot compare file identity from a directory listing on this
// platform. As verify does, it falls back to the same type, size and
// modification time, which agree for a file however it is described.
func sameFile(a, b fs.FileInfo) bool {
	return a.Mode().Type() == b.Mode().Type() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// sameDir cannot compare directory identity on this platform, and a
// directory's size and time differ between a listing, a lookup by name and
// an open handle; a directory is the same when it is still a directory. The
// link checks still apply.
func sameDir(a, b fs.FileInfo) bool { return a.IsDir() && b.IsDir() }
