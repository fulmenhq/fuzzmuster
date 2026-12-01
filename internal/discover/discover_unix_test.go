//go:build unix

package discover

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A Go test file swapped after listing, for a FIFO or a link, is refused
// and nothing blocks.
func TestGoFileSwappedAfterListing(t *testing.T) {
	src := "package p\nimport \"testing\"\nfunc FuzzOne(f *testing.F) {}\n"
	for name, tc := range map[string]struct {
		swap    func(full string) error
		mention string
	}{
		"fifo": {func(full string) error { return syscall.Mkfifo(full, 0o644) }, "changed while it was read"},
		"link": {func(full string) error { return os.Symlink("other.txt", full) }, "changed while it was read"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := tree(t, map[string]string{"p/p_test.go": src, "p/other.txt": src})
			ran := false
			beforeOpen = func(p string) {
				if p != "p/p_test.go" || ran {
					return
				}
				ran = true
				full := filepath.Join(dir, "p", "p_test.go")
				if err := os.Remove(full); err != nil {
					t.Error(err)
				}
				if err := tc.swap(full); err != nil {
					t.Error(err)
				}
			}
			t.Cleanup(func() { beforeOpen = func(string) {} })
			done := make(chan error, 1)
			go func() {
				_, err := find(t, dir)
				done <- err
			}()
			select {
			case err := <-done:
				if !ran {
					t.Fatal("the swap did not run")
				}
				refused(t, err, tc.mention)
			case <-time.After(10 * time.Second):
				t.Fatal("discovery blocked on the swapped file")
			}
		})
	}
}

// A hostile directory name is quoted and cut in a refusal.
func TestRefusalQuotesHostileNames(t *testing.T) {
	hostile := "x\x1b[31mRED\nINJECT" + strings.Repeat("y", 200)
	deep := filepath.Join(strings.Repeat("d/", maxDepth-1), hostile, "z", "w.txt")
	_, err := find(t, tree(t, map[string]string{filepath.ToSlash(deep): ""}))
	refused(t, err, "nests deeper than 32")
	if msg := err.Error(); strings.ContainsAny(msg, "\x1b\n") || !strings.HasSuffix(msg, `..."`) || len(msg) > 300 {
		t.Fatalf("refusal not quoted and cut: %q", msg)
	}
}
