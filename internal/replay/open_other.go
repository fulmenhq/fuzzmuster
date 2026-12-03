//go:build !(linux || darwin)

package replay

import "io/fs"

// Replay refuses on these hosts before it opens a seed or reads an embed
// list; the values only keep the package building.
const (
	openNonblock  = 0
	openNoFollow  = 0
	openDirectory = 0
)

type fileKey struct{ dev, ino uint64 }

func keyOf(fs.FileInfo) (fileKey, bool) { return fileKey{}, false }

func sameKey(_, _ fs.FileInfo) bool { return false }
