package project

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func example(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "examples", "toyparse", "fuzzmuster.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseExample(t *testing.T) {
	p, err := Parse(example(t))
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "toyparse" || len(p.Targets) != 3 || len(p.Profiles) != 2 {
		t.Fatalf("unexpected project: %+v", p)
	}
	m := p.Profiles["linux-mutate"]
	if m.Mode != "mutate" || m.Platform.OS != "linux" || m.Toolchain.Rust != "nightly-2026-11-01" ||
		m.Budget.PerTarget != "PT1H" || len(m.Requires) != 3 || *m.Requires[1].Mebibytes != 1024 {
		t.Fatalf("unexpected profile: %+v", m)
	}
	if s := p.Targets[1].Seeds; s.Dir != "fuzz/seeds/parse_stream" || s.Sources != nil {
		t.Fatalf("unexpected target: %+v", p.Targets[1])
	}
}

// A quoted value that starts with "!" is a string, not a tag.
func TestParseQuotedBangIsString(t *testing.T) {
	raw := strings.Replace(string(example(t)), "rust: nightly-2026-11-01", `rust: "!nightly"`, 1)
	p, err := Parse([]byte(raw))
	if err != nil || p.Profiles["linux-mutate"].Toolchain.Rust != "!nightly" {
		t.Fatalf("err = %v", err)
	}
}

func TestParseRefuses(t *testing.T) {
	good := string(example(t))
	for name, tc := range map[string]struct {
		raw  string
		want string
	}{
		"empty":            {"", "empty"},
		"comment only":     {"# nothing\n", "empty"},
		"two documents":    {good + "---\nversion: 0\n", "more than one"},
		"anchor":           {strings.Replace(good, "  public:\n", "  public: &p\n", 1), "anchors"},
		"alias":            {strings.Replace(strings.Replace(good, "  public:\n", "  public: &p\n", 1), "  linux-mutate:\n", "  other: *p\n  linux-mutate:\n", 1), "anchors"},
		"merge key":        {strings.Replace(good, "    mode: replay\n", "    mode: replay\n    <<: {}\n", 1), "merge"},
		"tag":              {strings.Replace(good, "version: 0", "version: !!int 0", 1), "tags"},
		"custom tag":       {strings.Replace(good, "project: toyparse", "project: !x toyparse", 1), "tags"},
		"bare tag scalar":  {strings.Replace(good, "project: toyparse", "project: ! toyparse", 1), "tags"},
		"bare tag int":     {strings.Replace(good, "mebibytes: 1024", "mebibytes: ! 1024", 1), "tags"},
		"bare tag map":     {strings.Replace(good, "  public:\n    mode: replay\n", "  public: ! {mode: replay}\n", 1), "tags"},
		"bare tag seq":     {strings.Replace(good, "    requires:\n", "    requires: !\n", 1), "tags"},
		"bare tag key":     {strings.Replace(good, "version: 0", "! version: 0", 1), "tags"},
		"utf-8 bom":        {"\ufeff" + good, "byte-order mark"},
		"lone cr":          {strings.ReplaceAll(good, "\n", "\r"), "line break"},
		"cr in the middle": {strings.Replace(good, "project: toyparse\n", "project: toyparse\rx: y\n", 1), "line break"},
		"nel":              {strings.Replace(good, "project: toyparse\n", "project: toyparse\u0085", 1), "line break"},
		"ls":               {strings.Replace(good, "project: toyparse\n", "project: toyparse\u2028", 1), "line break"},
		"ps":               {strings.Replace(good, "project: toyparse\n", "project: toyparse\u2029", 1), "line break"},
		"float":            {strings.Replace(good, "version: 0", "version: 0.0", 1), "!!float"},
		"timestamp":        {strings.Replace(good, "rust: nightly-2026-11-01", "rust: 2026-11-01", 1), "!!timestamp"},
		"hex integer":      {strings.Replace(good, "mebibytes: 1024", "mebibytes: 0x400", 1), "decimal integer"},
		"unsafe integer":   {strings.Replace(good, "mebibytes: 1024", "mebibytes: 9007199254740992", 1), "decimal integer"},
		"octal 1.1":        {strings.Replace(good, "mebibytes: 1024", "mebibytes: 01024", 1), "decimal integer"},
		"octal 1.2":        {strings.Replace(good, "mebibytes: 1024", "mebibytes: 0o2000", 1), "decimal integer"},
		"plus sign":        {strings.Replace(good, "mebibytes: 1024", "mebibytes: +1024", 1), "decimal integer"},
		"minus zero":       {strings.Replace(good, "mebibytes: 1024", "mebibytes: -0", 1), "decimal integer"},
		"underscore":       {strings.Replace(good, "mebibytes: 1024", "mebibytes: 1_024", 1), "decimal integer"},
		"duplicate key":    {strings.Replace(good, "version: 0\n", "version: 0\nversion: 0\n", 1), "repeated"},
		"non-string key":   {strings.Replace(good, "version: 0\n", "version: 0\n1: x\n", 1), "plain string"},
		"unknown field":    {strings.Replace(good, "version: 0\n", "version: 0\nextra: x\n", 1), "schema"},
		"replay budget":    {strings.Replace(good, "    mode: replay\n", "    mode: replay\n    budget:\n      per_target: PT1H\n", 1), "schema"},
		"dot-dot path":     {strings.Replace(good, "seeds: fuzz/seeds/parse_record", "seeds: ../seeds", 1), "schema"},
		"duplicate name":   {strings.Replace(good, "  - name: parse_stream", "  - name: parse_record", 1), "listed twice"},
		"unknown target":   {strings.Replace(good, "    mode: replay\n", "    mode: replay\n    targets: [nope]\n", 1), "not defined"},
		"control twice":    {strings.Replace(good, "      - control: outputs_outside_worktree\n", "      - control: outputs_outside_worktree\n      - control: outputs_outside_worktree\n", 1), "twice"},
		"too deep":         {"version: 0\nproject: x\nx: " + strings.Repeat("[", 40) + strings.Repeat("]", 40) + "\n", "nested"},
		"over size limit":  {good + "#" + strings.Repeat("x", MaxBytes) + "\n", "larger than"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.raw == good {
				t.Fatal("edit did not apply")
			}
			_, err := Parse([]byte(tc.raw))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

// The size limit is inclusive.
func TestParseSizeLimitBoundary(t *testing.T) {
	good := example(t)
	pad := func(n int) []byte {
		out := append(append([]byte{}, good...), '#')
		out = append(out, bytes.Repeat([]byte("x"), n-len(out)-1)...)
		return append(out, '\n')
	}
	if _, err := Parse(pad(MaxBytes)); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
	if _, err := Parse(pad(MaxBytes + 1)); err == nil {
		t.Fatal("one byte over the limit was admitted")
	}
}

// Nesting far past the schema's needs is refused quickly, by yaml.v3's own
// depth limit before ours.
func TestParseDeepNestingRefused(t *testing.T) {
	n := MaxBytes/2 - 8
	src := "a: " + strings.Repeat("[", n) + strings.Repeat("]", n)
	if _, err := Parse([]byte(src)); err == nil {
		t.Fatal("deep nesting was admitted")
	}
}

// CRLF line endings are admitted, and a bare tag is still found.
func TestParseCRLF(t *testing.T) {
	crlf := strings.ReplaceAll(string(example(t)), "\n", "\r\n")
	if _, err := Parse([]byte(crlf)); err != nil {
		t.Fatalf("CRLF refused: %v", err)
	}
	tagged := strings.Replace(crlf, "project: toyparse", "project: ! toyparse", 1)
	if _, err := Parse([]byte(tagged)); err == nil || !strings.Contains(err.Error(), "tags") {
		t.Fatalf("bare tag with CRLF: err = %v", err)
	}
}

// The nesting limit is inclusive; integers at ±(2^53 − 1) are admitted
// by the YAML subset (the schema then judges the field).
func TestParseBoundaries(t *testing.T) {
	nest := func(n int) string {
		return "version: 0\nx: " + strings.Repeat("[", n) + strings.Repeat("]", n) + "\n"
	}
	// The outermost sequence is at depth 1, so maxDepth brackets reach the limit.
	if _, err := Parse([]byte(nest(maxDepth))); err == nil || strings.Contains(err.Error(), "nested") {
		t.Fatalf("at the limit: %v (want a schema error, not a nesting one)", err)
	}
	if _, err := Parse([]byte(nest(maxDepth + 1))); err == nil || !strings.Contains(err.Error(), "nested") {
		t.Fatalf("over the limit: %v", err)
	}
	good := string(example(t))
	for _, v := range []string{"9007199254740991", "-9007199254740991"} {
		_, err := Parse([]byte(strings.Replace(good, "mebibytes: 1024", "mebibytes: "+v, 1)))
		if err != nil && strings.Contains(err.Error(), "decimal integer") {
			t.Errorf("%s refused by the YAML subset: %v", v, err)
		}
	}
	_, err := Parse([]byte(strings.Replace(good, "mebibytes: 1024", "mebibytes: -9007199254740992", 1)))
	if err == nil || !strings.Contains(err.Error(), "decimal integer") {
		t.Errorf("-2^53: %v", err)
	}
}
