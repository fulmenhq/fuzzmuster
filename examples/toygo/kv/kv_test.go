// SPDX-License-Identifier: MIT OR Apache-2.0

package kv

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzParse seeds from every line of ../testdata/cases.jsonl, once per mode
// (the first byte picks strict or lenient), and from each file in
// ../testdata/wire.
func FuzzParse(f *testing.F) {
	file, err := os.Open(filepath.Join("..", "testdata", "cases.jsonl"))
	if err != nil {
		f.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	sc := bufio.NewScanner(file)
	for sc.Scan() {
		var c struct {
			Input string `json:"input"`
		}
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			f.Fatal(err)
		}
		for _, mode := range []byte{0, 1} {
			f.Add(append([]byte{mode}, c.Input...))
		}
	}
	paths, err := filepath.Glob(filepath.Join("..", "testdata", "wire", "*.txt"))
	if err != nil {
		f.Fatal(err)
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(append([]byte{1}, b...))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		if len(in) == 0 {
			return
		}
		key, value, err := Parse(string(in[1:]), in[0]&1 == 1)
		if err != nil {
			return
		}
		if k, v, _ := Parse(Render(key, value), false); k != key || v != value {
			t.Fatalf("round trip changed the line")
		}
	})
}

// FuzzRender seeds from each file in ../testdata/render: a key, a newline,
// and a value.
func FuzzRender(f *testing.F) {
	paths, err := filepath.Glob(filepath.Join("..", "testdata", "render", "*.txt"))
	if err != nil {
		f.Fatal(err)
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(string(b))
	}
	f.Fuzz(func(t *testing.T, in string) {
		key, value, _ := strings.Cut(in, "\n")
		if strings.Contains(key, "=") {
			return
		}
		if k, v, _ := Parse(Render(key, value), false); k != key || v != value {
			t.Fatalf("render did not parse back")
		}
	})
}
