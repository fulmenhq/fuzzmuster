package discover

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func find(t *testing.T, dir string, adapters ...string) ([]Target, error) {
	t.Helper()
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	return Find(r, adapters)
}

func names(ts []Target) string {
	var s []string
	for _, t := range ts {
		s = append(s, t.Adapter+":"+t.Path+":"+t.Name+":"+t.Entry)
	}
	return strings.Join(s, " ")
}

// The synthetic project's three cargo-fuzz targets are found as its
// project file declares them.
func TestFindsTheSyntheticProject(t *testing.T) {
	got, err := find(t, filepath.Join("..", "..", "examples", "toyparse"))
	if err != nil {
		t.Fatal(err)
	}
	want := "cargo-fuzz:fuzz:parse_record:parse_record cargo-fuzz:fuzz:parse_stream:parse_stream cargo-fuzz:fuzz:render_record:render_record"
	if names(got) != want {
		t.Fatalf("found %s", names(got))
	}
}

const goFuzz = `package p

import (
	"testing"
	tt "testing"
)

func FuzzParseRecord(f *testing.F) {}
func FuzzParseJSONRecord(f *tt.F)  {}
func Fuzz2Step(f *testing.F)       {}
func Fuzzy(f *testing.F)           {} // lower case after Fuzz: not a fuzz test
func FuzzTwo(f *testing.F, n int)  {} // wrong signature
func FuzzRet(f *testing.F) error   { return nil }
func FuzzT(t *testing.T)           {}
func FuzzGen[T any](f *testing.F)  {}
func (x) FuzzMethod(f *testing.F)  {}
func helper()                      {}
`

func TestFindsGoFuzzTests(t *testing.T) {
	dir := tree(t, map[string]string{
		"pkg/p_test.go":          goFuzz,
		"pkg/p.go":               "package p\nfunc FuzzNotATest(f *testing.F) {}\n",
		"pkg/broken_test.go":     "package p\nfunc FuzzBroken(",
		"vendor/v/v_test.go":     goFuzz,
		"testdata/d/d_test.go":   goFuzz,
		".hidden/h/h_test.go":    goFuzz,
		"other/noimport_test.go": "package o\nfunc FuzzX(f *testing.F) {}\n",
		"other/blank_test.go":    "package o\nimport _ \"testing\"\nfunc FuzzY(f *testing.F) {}\n",
		"other/shadowed_test.go": "package o\nimport t \"testing\"\nfunc FuzzZ(f *testing.F) {}\n",
		"other/named_test.go":    "package o\nimport \"testing\"\nfunc FuzzNamed(f *testing.F) {}\n",
	})
	got, err := find(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := "go-native:pkg:2_step:Fuzz2Step go-native:other:named:FuzzNamed go-native:pkg:parse_json_record:FuzzParseJSONRecord go-native:pkg:parse_record:FuzzParseRecord"
	if names(got) != want {
		t.Fatalf("found %s\nwant  %s", names(got), want)
	}
}

// A Go fuzz function per file, importing testing.
func goTargets(pkg string, funcs ...string) string {
	s := "package " + pkg + "\nimport \"testing\"\n"
	for _, f := range funcs {
		s += "func " + f + "(f *testing.F) {}\n"
	}
	return s
}

// Paired Rust and Go targets, laid out as a library with cargo-fuzz targets
// under fuzz/ and the same names as Go fuzz tests in one package, are all
// listed: every name takes its toolchain's prefix.
func TestPairedRustAndGoTargets(t *testing.T) {
	dir := tree(t, map[string]string{
		"fuzz/Cargo.toml":                      "",
		"fuzz/fuzz_targets/load.rs":            "",
		"fuzz/fuzz_targets/decode_wire.rs":     "",
		"fuzz/fuzz_targets/emit_round_trip.rs": "",
		"fuzz/fuzz_targets/lint_yaml11.rs":     "",
		"fuzz/fuzz_targets/encode.rs":          "",
		"yaml/fuzz_test.go":                    goTargets("yaml", "FuzzLoad", "FuzzDecodeWire", "FuzzEmitRoundTrip", "FuzzLintYAML11", "FuzzEncode"),
	})
	got, err := find(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := "go-native:yaml:go.decode_wire:FuzzDecodeWire go-native:yaml:go.emit_round_trip:FuzzEmitRoundTrip " +
		"go-native:yaml:go.encode:FuzzEncode go-native:yaml:go.lint_yaml11:FuzzLintYAML11 go-native:yaml:go.load:FuzzLoad " +
		"cargo-fuzz:fuzz:rust.decode_wire:decode_wire cargo-fuzz:fuzz:rust.emit_round_trip:emit_round_trip " +
		"cargo-fuzz:fuzz:rust.encode:encode cargo-fuzz:fuzz:rust.lint_yaml11:lint_yaml11 cargo-fuzz:fuzz:rust.load:load"
	if names(got) != want {
		t.Fatalf("found %s\nwant  %s", names(got), want)
	}
	// With one adapter, names stay bare.
	got, err = find(t, dir, "go-native")
	want = "go-native:yaml:decode_wire:FuzzDecodeWire go-native:yaml:emit_round_trip:FuzzEmitRoundTrip " +
		"go-native:yaml:encode:FuzzEncode go-native:yaml:lint_yaml11:FuzzLintYAML11 go-native:yaml:load:FuzzLoad"
	if err != nil || names(got) != want {
		t.Fatalf("go-native only: %s, %v", names(got), err)
	}
}

// Targets of one adapter that share a name take the last element of their
// path; targets whose names are not shared keep them.
func TestSharedNamesTakeTheirPath(t *testing.T) {
	files := map[string]string{
		"kv/kv_test.go":   goTargets("kv", "FuzzLoad", "FuzzParse"),
		"doc/doc_test.go": goTargets("doc", "FuzzLoad"),
	}
	got, err := find(t, tree(t, files))
	want := "go-native:doc:doc.load:FuzzLoad go-native:kv:kv.load:FuzzLoad go-native:kv:parse:FuzzParse"
	if err != nil || names(got) != want {
		t.Fatalf("found %s, %v\nwant  %s", names(got), err, want)
	}
	files["fuzz/Cargo.toml"], files["fuzz/fuzz_targets/load.rs"] = "", ""
	got, err = find(t, tree(t, files))
	want = "go-native:doc:go.doc.load:FuzzLoad go-native:kv:go.kv.load:FuzzLoad go-native:kv:go.parse:FuzzParse cargo-fuzz:fuzz:rust.load:load"
	if err != nil || names(got) != want {
		t.Fatalf("found %s, %v\nwant  %s", names(got), err, want)
	}
}

func TestSnake(t *testing.T) {
	for in, want := range map[string]string{
		"ParseRecord": "parse_record", "ParseJSONRecord": "parse_json_record", "JSON": "json",
		"X": "x", "Parse2": "parse2", "HTTPServer": "http_server", "A1B": "a1_b", "": "",
	} {
		if got := snake(in); got != want {
			t.Errorf("snake(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAdapterFilter(t *testing.T) {
	dir := tree(t, map[string]string{
		"fuzz/Cargo.toml":            "",
		"fuzz/fuzz_targets/one.rs":   "",
		"fuzz/fuzz_targets/notes.md": "",
		"pkg/p_test.go":              "package p\nimport \"testing\"\nfunc FuzzTwo(f *testing.F) {}\n",
	})
	for adapter, want := range map[string]string{
		"":           "go-native:pkg:go.two:FuzzTwo cargo-fuzz:fuzz:rust.one:one",
		"cargo-fuzz": "cargo-fuzz:fuzz:one:one",
		"go-native":  "go-native:pkg:two:FuzzTwo",
	} {
		var as []string
		if adapter != "" {
			as = []string{adapter}
		}
		got, err := find(t, dir, as...)
		if err != nil || names(got) != want {
			t.Errorf("%q: %s, %v", adapter, names(got), err)
		}
	}
}

// A fuzz_targets directory without a Cargo.toml is not the cargo fuzz
// layout.
func TestCargoFuzzNeedsManifest(t *testing.T) {
	got, err := find(t, tree(t, map[string]string{"fuzz/fuzz_targets/one.rs": ""}))
	if err != nil || len(got) != 0 {
		t.Fatalf("%s, %v", names(got), err)
	}
}

func refused(t *testing.T, err error, mention string) {
	t.Helper()
	var de *Error
	if !errors.As(err, &de) || !strings.Contains(err.Error(), mention) {
		t.Fatalf("err = %v, want a refusal mentioning %q", err, mention)
	}
}

func TestRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		files   map[string]string
		mention string
	}{
		"duplicate name": {map[string]string{
			"a/fuzz/Cargo.toml": "", "a/fuzz/fuzz_targets/one.rs": "",
			"b/fuzz/Cargo.toml": "", "b/fuzz/fuzz_targets/one.rs": "",
		}, "the name fuzz.one is found twice"},
		"qualified name too long": {map[string]string{
			"fuzz/Cargo.toml": "", "fuzz/fuzz_targets/" + strings.Repeat("a", 62) + ".rs": "",
			"b/b_test.go": "package b\nimport \"testing\"\nfunc FuzzOne(f *testing.F) {}\n",
		}, `the name "rust.` + strings.Repeat("a", 62) + `" does not fit`},
		"bad name": {map[string]string{"fuzz/Cargo.toml": "", "fuzz/fuzz_targets/Bad.rs": ""}, `the name "Bad"`},
		"root package": {map[string]string{"r_test.go": "package r\nimport \"testing\"\nfunc FuzzRoot(f *testing.F) {}\n"},
			"is the project directory itself"},
		"oversized test file": {map[string]string{"p/big_test.go": "package p\n" + strings.Repeat("//\n", MaxFileBytes/3+1)}, "larger than"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := find(t, tree(t, tc.files))
			refused(t, err, tc.mention)
		})
	}
}

// Links are neither followed nor read.
func TestLinksAreNotFollowed(t *testing.T) {
	outside := tree(t, map[string]string{
		"pkg/p_test.go":            "package p\nimport \"testing\"\nfunc FuzzOut(f *testing.F) {}\n",
		"fuzz/Cargo.toml":          "",
		"fuzz/fuzz_targets/out.rs": "",
	})
	dir := t.TempDir()
	for _, l := range []struct{ target, at string }{
		{filepath.Join(outside, "pkg"), "pkg"},
		{filepath.Join(outside, "fuzz"), "fuzz"},
		{filepath.Join(outside, "pkg", "p_test.go"), "x_test.go"},
	} {
		if err := os.Symlink(l.target, filepath.Join(dir, l.at)); err != nil {
			if runtime.GOOS == "windows" {
				t.Skip("symlinks need privileges on this Windows host")
			}
			t.Fatal(err)
		}
	}
	got, err := find(t, dir)
	if err != nil || len(got) != 0 {
		t.Fatalf("%s, %v", names(got), err)
	}
}

// The cargo fuzz marker files and target files are held to the same rule:
// a linked Cargo.toml or fuzz_targets marks nothing, and a linked target
// source is not a target.
func TestLinkedMarkersAreNotFollowed(t *testing.T) {
	outside := tree(t, map[string]string{"Cargo.toml": "", "fuzz_targets/out.rs": "", "linked.rs": ""})
	link := func(t *testing.T, target, at string) {
		t.Helper()
		if err := os.Symlink(target, at); err != nil {
			if runtime.GOOS == "windows" {
				t.Skip("symlinks need privileges on this Windows host")
			}
			t.Fatal(err)
		}
	}
	t.Run("linked Cargo.toml", func(t *testing.T) {
		dir := tree(t, map[string]string{"fuzz/fuzz_targets/a.rs": ""})
		link(t, filepath.Join(outside, "Cargo.toml"), filepath.Join(dir, "fuzz", "Cargo.toml"))
		if got, err := find(t, dir); err != nil || len(got) != 0 {
			t.Fatalf("%s, %v", names(got), err)
		}
	})
	t.Run("linked fuzz_targets", func(t *testing.T) {
		dir := tree(t, map[string]string{"fuzz/Cargo.toml": ""})
		link(t, filepath.Join(outside, "fuzz_targets"), filepath.Join(dir, "fuzz", "fuzz_targets"))
		if got, err := find(t, dir); err != nil || len(got) != 0 {
			t.Fatalf("%s, %v", names(got), err)
		}
	})
	t.Run("linked target source", func(t *testing.T) {
		dir := tree(t, map[string]string{"fuzz/Cargo.toml": "", "fuzz/fuzz_targets/a.rs": ""})
		link(t, filepath.Join(outside, "linked.rs"), filepath.Join(dir, "fuzz", "fuzz_targets", "b.rs"))
		got, err := find(t, dir)
		if err != nil || names(got) != "cargo-fuzz:fuzz:a:a" {
			t.Fatalf("%s, %v", names(got), err)
		}
	})
}

func TestWalkLimits(t *testing.T) {
	goTest := "package p\nimport \"testing\"\nfunc FuzzOne(f *testing.F) {}\n"
	t.Run("depth", func(t *testing.T) {
		deep := strings.Repeat("d/", maxDepth+1)
		_, err := find(t, tree(t, map[string]string{deep + "x.txt": ""}))
		refused(t, err, "nests deeper than 32")
		at := strings.Repeat("d/", maxDepth)
		if _, err := find(t, tree(t, map[string]string{at + "x.txt": ""})); err != nil {
			t.Fatalf("at the depth limit: %v", err)
		}
	})
	t.Run("entries", func(t *testing.T) {
		saved := entryLimit
		t.Cleanup(func() { entryLimit = saved })
		files := map[string]string{"p/a.txt": "", "p/b.txt": ""} // p, a.txt, b.txt
		entryLimit = 3
		if _, err := find(t, tree(t, files)); err != nil {
			t.Fatalf("at the limit: %v", err)
		}
		entryLimit = 2
		_, err := find(t, tree(t, files))
		refused(t, err, "more than 2 files and directories")
	})
	t.Run("Go bytes in all", func(t *testing.T) {
		saved := goByteLimit
		t.Cleanup(func() { goByteLimit = saved })
		files := map[string]string{"p/a_test.go": goTest, "p/b_test.go": goTest}
		goByteLimit = int64(2 * len(goTest))
		if _, err := find(t, tree(t, files)); err == nil {
			// Two targets of one name and path: the walk finished and check ran.
			t.Fatal("want the duplicate refused")
		} else if strings.Contains(err.Error(), "bytes of Go test files") {
			t.Fatalf("at the limit: %v", err)
		}
		goByteLimit--
		_, err := find(t, tree(t, files))
		refused(t, err, "bytes of Go test files")
	})
}

// A project file holds at most 256 targets.
func TestTooManyTargets(t *testing.T) {
	files := map[string]string{"fuzz/Cargo.toml": ""}
	for i := range 257 {
		files[fmt.Sprintf("fuzz/fuzz_targets/t%03d.rs", i)] = ""
	}
	_, err := find(t, tree(t, files))
	refused(t, err, "257 targets found; a project file holds at most 256")
	delete(files, "fuzz/fuzz_targets/t256.rs")
	if got, err := find(t, tree(t, files)); err != nil || len(got) != 256 {
		t.Fatalf("%d targets, %v", len(got), err)
	}
}
