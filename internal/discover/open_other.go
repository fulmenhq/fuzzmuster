//go:build !unix

package discover

import "io/fs"

// openFlags has no non-blocking form on this platform.
const openFlags = 0

// sameFile cannot compare file identity from a directory listing on this
// platform. As the plan's seed walk does, it falls back to the same type,
// size and modification time.
func sameFile(a, b fs.FileInfo) bool {
	return a.Mode().Type() == b.Mode().Type() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
