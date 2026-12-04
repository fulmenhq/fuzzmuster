// Package discover finds fuzz targets in a source tree, for `init`. It reads
// files only: nothing is run, nothing is fetched, and no link is followed.
// Discovery suggests; the project file it seeds is reviewed and decides.
package discover

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Walk limits.
const (
	MaxEntries   = 100000  // files and directories visited
	MaxFileBytes = 4 << 20 // one Go test file parsed
	MaxGoBytes   = 1 << 28 // Go test files parsed in total
	maxDepth     = 32
)

// The limits in force; tests lower them.
var (
	entryLimit        = MaxEntries
	goByteLimit int64 = MaxGoBytes
)

// The name and entry patterns of project.schema.json.
var (
	namePattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	entryPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	relPath      = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*(/[A-Za-z0-9_-][A-Za-z0-9._-]*)*$`)
)

// Adapters are the adapters discovery knows, in the project schema's
// enum.
var Adapters = []string{"cargo-fuzz", "go-native"}

// Target is a discovered fuzz target.
type Target struct {
	Name    string `json:"name"`
	Adapter string `json:"adapter"`
	Path    string `json:"path"`
	Entry   string `json:"entry"`

	from string // the file it was found in, for messages
}

// Error is a discovery that cannot become a project file.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func refuse(format string, a ...any) error { return &Error{fmt.Sprintf(format, a...)} }

// maxQuoted bounds a value quoted in a refusal, in bytes.
const maxQuoted = 200

// quote quotes a path or name for a refusal, cut to maxQuoted bytes, so a
// hostile file name cannot carry control bytes or bulk into a message.
func quote(s string) string {
	if len(s) > maxQuoted {
		s = s[:maxQuoted] + "..."
	}
	return strconv.Quote(s)
}

// beforeOpen runs just before a listed Go test file is opened; tests swap
// the file there, as a concurrent writer could.
var beforeOpen = func(string) {}

// skipDirs are never entered: build output, vendored code and test data.
var skipDirs = map[string]bool{"vendor": true, "testdata": true, "target": true, "node_modules": true}

// Find walks root for the targets of the given adapters (all when empty),
// sorted by name. Names are suggested as qualify describes. A name or path
// the project file cannot hold, and two targets that still share a name,
// are refused with the candidates named.
func Find(root *os.Root, adapters []string) ([]Target, error) {
	want := map[string]bool{}
	for _, a := range adapters {
		want[a] = true
	}
	if len(want) == 0 {
		for _, a := range Adapters {
			want[a] = true
		}
	}
	w := &walker{root: root, fsys: root.FS(), want: want}
	if err := w.dir(".", 0); err != nil {
		return nil, err
	}
	qualify(w.found)
	return check(w.found)
}

// prefixes are the name prefixes of each adapter's targets when more than
// one adapter's targets are found: the toolchain the adapter runs.
var prefixes = map[string]string{"cargo-fuzz": "rust", "go-native": "go"}

// qualify suggests names that do not collide. When the targets of more
// than one adapter are found, every name takes its adapter's prefix and a
// dot (go.load, rust.load), so paired Rust and Go targets are both listed.
// Targets of one adapter that share a name take the last element of their
// path as well (go.kv.load). The adapter field, not the name, stays the
// authority on how a target runs.
func qualify(found []Target) {
	adapters := map[string]bool{}
	shared := map[[2]string]int{}
	for _, t := range found {
		adapters[t.Adapter] = true
		shared[[2]string{t.Adapter, t.Name}]++
	}
	for i, t := range found {
		name := t.Name
		if shared[[2]string{t.Adapter, t.Name}] > 1 {
			name = path.Base(t.Path) + "." + name
		}
		if len(adapters) > 1 {
			name = prefixes[t.Adapter] + "." + name
		}
		found[i].Name = name
	}
}

type walker struct {
	root    *os.Root
	fsys    fs.FS
	want    map[string]bool
	found   []Target
	entries int
	goBytes int64
}

func (w *walker) dir(dir string, depth int) error {
	if depth > maxDepth {
		return refuse("the tree nests deeper than %d directories below %s", maxDepth, quote(dir))
	}
	entries, err := fs.ReadDir(w.fsys, dir)
	if err != nil {
		return refuse("cannot list %s: %v", quote(dir), pathErr(err))
	}
	if w.want["cargo-fuzz"] {
		if err := w.cargoFuzz(dir, entries); err != nil {
			return err
		}
	}
	for _, e := range entries {
		if w.entries++; w.entries > entryLimit {
			return refuse("more than %d files and directories; run init in the directory that holds the fuzz targets", entryLimit)
		}
		name := e.Name()
		p := path.Join(dir, name)
		// Links and special files are not followed or read.
		switch t := e.Type(); {
		case t.IsDir():
			if strings.HasPrefix(name, ".") || skipDirs[name] {
				continue
			}
			if err := w.dir(p, depth+1); err != nil {
				return err
			}
		case t.IsRegular() && w.want["go-native"] && strings.HasSuffix(name, "_test.go"):
			if err := w.goFile(p, e); err != nil {
				return err
			}
		}
	}
	return nil
}

// cargoFuzz finds the `cargo fuzz` layout: a Cargo.toml beside a
// fuzz_targets directory, one candidate per fuzz_targets/<name>.rs. The
// manifest is not read, so a candidate is a layout match, not a checked
// [[bin]]. Like every entry, a linked Cargo.toml, fuzz_targets or source
// is ignored.
func (w *walker) cargoFuzz(dir string, entries []fs.DirEntry) error {
	var manifest, targets bool
	for _, e := range entries {
		switch {
		case e.Name() == "Cargo.toml" && e.Type().IsRegular():
			manifest = true
		case e.Name() == "fuzz_targets" && e.Type().IsDir():
			targets = true
		}
	}
	if !manifest || !targets {
		return nil
	}
	sources, err := fs.ReadDir(w.fsys, path.Join(dir, "fuzz_targets"))
	if err != nil {
		return refuse("cannot list %s: %v", quote(path.Join(dir, "fuzz_targets")), pathErr(err))
	}
	for _, e := range sources {
		stem, ok := strings.CutSuffix(e.Name(), ".rs")
		if !ok || !e.Type().IsRegular() {
			continue
		}
		w.found = append(w.found, Target{Name: stem, Adapter: "cargo-fuzz", Path: dir, Entry: stem, from: path.Join(dir, "fuzz_targets", e.Name())})
	}
	return nil
}

// goFile finds each `func FuzzXxx(f *testing.F)` in a Go test file.
func (w *walker) goFile(p string, e fs.DirEntry) error {
	dir := path.Dir(p)
	listed, err := e.Info()
	if err != nil {
		return refuse("cannot read %s: %v", quote(p), pathErr(err))
	}
	beforeOpen(p)
	f, err := w.root.OpenFile(p, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return refuse("cannot read %s: %v", quote(p), pathErr(err))
	}
	defer func() { _ = f.Close() }()
	// What was opened must be the regular file the listing named, not a
	// FIFO or a link's target swapped in since. Both checks are needed: a
	// file system may give a new file the inode of one just removed.
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || !sameFile(listed, info) {
		return refuse("%s changed while it was read", quote(p))
	}
	src, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return refuse("cannot read %s: %v", quote(p), pathErr(err))
	}
	if len(src) > MaxFileBytes {
		return refuse("%s is larger than %d bytes", quote(p), MaxFileBytes)
	}
	if w.goBytes += int64(len(src)); w.goBytes > goByteLimit {
		return refuse("more than %d bytes of Go test files", goByteLimit)
	}
	file, err := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
	if err != nil {
		// A file that does not parse cannot hold a target go test runs.
		return nil
	}
	// The names the file imports "testing" under; a blank or dot import
	// gives none.
	testing := map[string]bool{}
	for _, imp := range file.Imports {
		if imp.Path.Value != `"testing"` {
			continue
		}
		name := "testing"
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name != "_" && name != "." {
			testing[name] = true
		}
	}
	if len(testing) == 0 {
		return nil
	}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !isFuzzName(fn.Name.Name) || !takesF(fn.Type, testing) {
			continue
		}
		w.found = append(w.found, Target{Name: snake(strings.TrimPrefix(fn.Name.Name, "Fuzz")), Adapter: "go-native", Path: dir, Entry: fn.Name.Name, from: p})
	}
	return nil
}

// isFuzzName is go test's rule: Fuzz, then nothing or a name not starting
// with a lower-case letter.
func isFuzzName(name string) bool {
	rest, ok := strings.CutPrefix(name, "Fuzz")
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	r := []rune(rest)[0]
	return !unicode.IsLower(r)
}

// takesF is a signature of exactly one parameter, *<testing>.F, and no
// results or type parameters.
func takesF(t *ast.FuncType, testing map[string]bool) bool {
	if t.TypeParams != nil || (t.Results != nil && len(t.Results.List) > 0) || len(t.Params.List) != 1 || len(t.Params.List[0].Names) > 1 {
		return false
	}
	star, ok := t.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "F" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && testing[pkg.Name]
}

// snake turns a Go name into a target name: ParseRecord is parse_record,
// ParseJSONRecord is parse_json_record.
func snake(s string) string {
	r := []rune(s)
	var b strings.Builder
	for i, c := range r {
		if unicode.IsUpper(c) {
			prevLower := i > 0 && (unicode.IsLower(r[i-1]) || unicode.IsDigit(r[i-1]))
			nextLower := i > 0 && i+1 < len(r) && unicode.IsLower(r[i+1]) && unicode.IsUpper(r[i-1])
			if prevLower || nextLower {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(c))
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

// check refuses what a project file cannot hold, and sorts by name.
func check(found []Target) ([]Target, error) {
	sort.Slice(found, func(i, j int) bool {
		if found[i].Name != found[j].Name {
			return found[i].Name < found[j].Name
		}
		return found[i].from < found[j].from
	})
	var bad []string
	for i, t := range found {
		switch {
		case !namePattern.MatchString(t.Name):
			bad = append(bad, fmt.Sprintf("%s in %s: the name %s does not fit the project file's pattern", quote(t.Entry), quote(t.from), quote(t.Name)))
		case !entryPattern.MatchString(t.Entry):
			bad = append(bad, fmt.Sprintf("%s: the entry %s does not fit the project file's pattern", quote(t.from), quote(t.Entry)))
		case !relPath.MatchString(t.Path) || len(t.Path) > 256:
			why := "is not a project path"
			if t.Path == "." {
				why = "is the project directory itself, which a v0 project file cannot name"
			}
			bad = append(bad, fmt.Sprintf("%s in %s: the path %s %s", t.Name, quote(t.from), quote(t.Path), why))
		case i > 0 && found[i-1].Name == t.Name:
			bad = append(bad, fmt.Sprintf("the name %s is found twice, in %s and %s", t.Name, quote(found[i-1].from), quote(t.from)))
		}
	}
	if len(bad) > 0 {
		if len(bad) > 10 {
			bad = append(bad[:10], fmt.Sprintf("and %d more", len(bad)-10))
		}
		return nil, refuse("the discovered targets cannot be written as found; edit the names or write the file by hand:\n  %s", strings.Join(bad, "\n  "))
	}
	if len(found) > 256 {
		return nil, refuse("%d targets found; a project file holds at most 256", len(found))
	}
	return found, nil
}

func pathErr(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
