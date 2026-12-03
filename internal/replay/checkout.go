package replay

import (
	"os"
	"path/filepath"
)

// vcsMarkers are the entries that make a directory a checkout's root.
var vcsMarkers = []string{".git", ".hg", ".svn", ".jj", ".bzr"}

// enclosingCheckouts returns every directory at or above each of dirs that
// holds a version-control entry, resolved through links.
func enclosingCheckouts(dirs ...string) ([]string, error) {
	seen := map[string]bool{}
	var roots []string
	for _, d := range dirs {
		d, err := filepath.EvalSymlinks(d)
		if err != nil {
			return nil, err
		}
		d, err = filepath.Abs(d)
		if err != nil {
			return nil, err
		}
		for {
			for _, m := range vcsMarkers {
				if _, err := os.Lstat(filepath.Join(d, m)); err == nil && !seen[d] {
					seen[d] = true
					roots = append(roots, d)
				}
			}
			parent := filepath.Dir(d)
			if parent == d {
				break
			}
			d = parent
		}
	}
	return roots, nil
}

// within reports whether path lies at or below any of roots. The path is
// resolved through links, and each of its ancestors is compared with each
// root by file identity, so a link or a case-folding file system cannot
// hide the relation. A path that does not exist yet is judged by its
// nearest existing ancestor.
func within(path string, roots []string) (bool, error) {
	if len(roots) == 0 {
		return false, nil
	}
	p, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
			break
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		p = parent
	}
	var rootInfo []os.FileInfo
	for _, r := range roots {
		fi, err := os.Stat(r)
		if err != nil {
			return false, err
		}
		rootInfo = append(rootInfo, fi)
	}
	for d := p; ; d = filepath.Dir(d) {
		if fi, err := os.Stat(d); err == nil {
			for _, ri := range rootInfo {
				if os.SameFile(fi, ri) {
					return true, nil
				}
			}
		}
		if filepath.Dir(d) == d {
			return false, nil
		}
	}
}

// checkOutside refuses the private directory or the module cache inside an
// enclosing checkout. It runs on every replay, whether or not the plan
// lists outputs_outside_worktree (design § Controls).
func checkOutside(roots []string, named map[string]string) error {
	for _, what := range []string{"private directory", "module cache"} {
		p := named[what]
		if p == "" {
			continue
		}
		in, err := within(p, roots)
		if err != nil {
			return refuse(HostInvalid, "cannot check whether the %s is inside a checkout", what)
		}
		if in {
			return refuse(HostInvalid, "the %s is inside a source checkout; replay keeps its outputs and caches outside every checkout", what)
		}
	}
	return nil
}
