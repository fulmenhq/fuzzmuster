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
// modification time.
func sameFile(a, b fs.FileInfo) bool {
	return a.Mode().Type() == b.Mode().Type() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
