package verify

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
)

func recordPath(b *bundle, rec map[string]any) string {
	return "records/" + strings.TrimPrefix(b.digest(rec), "sha256:") + ".json"
}

// A record file is admitted up to MaxRecordBytes, whitespace included, and
// is record_invalid one byte over. Its pin is the digest of the canonical
// form, so padding does not change it.
func TestRecordSizeLimitBoundary(t *testing.T) {
	for _, tc := range []struct {
		size    int
		invalid bool
	}{
		{MaxRecordBytes, false},
		{MaxRecordBytes + 1, true},
	} {
		t.Run(fmt.Sprint(tc.size), func(t *testing.T) {
			b := loadCase(t, "complete-clean")
			a := b.attempt("parse_stream")
			fsys := b.files()
			path := recordPath(b, a)
			data := fsys[path].Data
			fsys[path] = &fstest.MapFile{Data: append(append([]byte{}, data...), bytes.Repeat([]byte(" "), tc.size-len(data))...)}
			if tc.invalid {
				expect(t, problems(t, fsys, cleanPlan(t)), "record_invalid  "+a["record_id"].(string))
			} else {
				expect(t, problems(t, fsys, cleanPlan(t)))
			}
		})
	}
}

// sparseFile creates a file of the given size without writing its bytes.
func sparseFile(t *testing.T, path string, size int64) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Truncate(size); err != nil {
		t.Skip("cannot create a sparse file: ", err)
	}
}

func listedSize(files fstest.MapFS) int64 {
	var n int64
	for _, f := range files {
		n += int64(len(f.Data))
	}
	return n
}

// The bundle is admitted up to MaxBundleBytes over every listed file and is
// bundle_invalid one byte over, where no single directory is over the limit
// on its own. The large body is unreferenced, so it is listed but never
// read.
func TestBundleSizeLimitBoundary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sparse files are not sparse by default on this platform")
	}
	b := loadCase(t, "complete-clean")
	files := b.files()
	big := strings.Repeat("f", 64)
	rest := MaxBundleBytes - listedSize(files)
	for _, tc := range []struct {
		size int64
		want []string
	}{
		{rest, []string{"body_unreferenced   sha256:" + big}},
		{rest + 1, []string{"bundle_invalid"}},
	} {
		t.Run(fmt.Sprint(tc.size-rest), func(t *testing.T) {
			dir := writeBundle(t, files)
			sparseFile(t, filepath.Join(dir, "bodies", big), tc.size)
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			expect(t, problems(t, DirFS(root), cleanPlan(t)), tc.want...)
		})
	}
}

// One directory is refused while it is listed as soon as its own files pass
// MaxBundleBytes, before the rest of the bundle is listed.
func TestDirectorySizeLimitBoundary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sparse files are not sparse by default on this platform")
	}
	for _, tc := range []struct {
		size    int64
		refused bool
	}{
		{MaxBundleBytes, false},
		{MaxBundleBytes + 1, true},
	} {
		t.Run(fmt.Sprint(tc.size-MaxBundleBytes), func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "bodies"), 0o755); err != nil {
				t.Fatal(err)
			}
			sparseFile(t, filepath.Join(dir, "bodies", strings.Repeat("e", 64)), tc.size)
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			_, err = scanDir(DirFS(root), "bodies", bodyName, MaxBodyFiles, map[string]os.FileInfo{}, 0)
			if (err != nil) != tc.refused {
				t.Errorf("err = %v, refused want %v", err, tc.refused)
			}
		})
	}
}
