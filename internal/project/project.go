// Package project reads the fuzzmuster project file (fuzzmuster.yaml).
//
// The file is reviewed by hand, so the YAML admitted is the plain subset that
// maps one to one onto JSON: one document, block or flow mappings and
// sequences, string keys, and string, integer, boolean or null scalars.
// Anchors, aliases, merge keys, explicit tags, floats and timestamps are
// refused. The decoded value is then checked against project.schema.json.
package project

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/fulmenhq/fuzzmuster/internal/records"
)

// MaxBytes bounds the project file.
const MaxBytes = 1 << 20

// maxDepth bounds nesting; the schema needs five levels.
const maxDepth = 16

var decimal = regexp.MustCompile(`^(0|-?[1-9][0-9]*)$`)

// Project is a validated project file.
type Project struct {
	Version  int                `json:"version"`
	Name     string             `json:"project"`
	Targets  []Target           `json:"targets"`
	Profiles map[string]Profile `json:"profiles"`
}

// Target is one fuzz target.
type Target struct {
	Name          string `json:"name"`
	Adapter       string `json:"adapter"`
	Path          string `json:"path"`
	Entry         string `json:"entry"`
	Seeds         Seeds  `json:"seeds"`
	ExpectedCases int64  `json:"expected_cases"` // 0 when not declared
}

// Seeds are a target's reviewed seeds: one directory (Dir), or a list of
// files and directories (Sources). Both are empty when none are declared.
type Seeds struct {
	Dir     string
	Sources []string
}

// UnmarshalJSON accepts the two forms the schema admits.
func (s *Seeds) UnmarshalJSON(b []byte) error {
	*s = Seeds{}
	if bytes.HasPrefix(bytes.TrimSpace(b), []byte("[")) {
		return json.Unmarshal(b, &s.Sources)
	}
	return json.Unmarshal(b, &s.Dir)
}

// None reports whether no seeds are declared.
func (s Seeds) None() bool { return s.Dir == "" && len(s.Sources) == 0 }

// Key identifies the seeds: targets with the same key share one manifest.
func (s Seeds) Key() string {
	if s.Sources == nil {
		return "dir\x00" + s.Dir
	}
	return "list\x00" + strings.Join(s.Sources, "\x00")
}

// String names the seeds in messages.
func (s Seeds) String() string {
	if s.Sources == nil {
		return s.Dir
	}
	return "[" + strings.Join(s.Sources, ", ") + "]"
}

// Profile is one named way to run the targets.
type Profile struct {
	Mode     string   `json:"mode"`
	Targets  []string `json:"targets"`
	Platform *struct {
		OS   string `json:"os"`
		Arch string `json:"arch"`
	} `json:"platform"`
	Toolchain *struct {
		Rust      string `json:"rust"`
		Go        string `json:"go"`
		Sanitizer string `json:"sanitizer"`
	} `json:"toolchain"`
	Budget *struct {
		PerTarget string `json:"per_target"`
	} `json:"budget"`
	Requires []records.Control `json:"requires"`
}

// Parse decodes and validates a project file.
func Parse(raw []byte) (*Project, error) {
	if len(raw) > MaxBytes {
		return nil, fmt.Errorf("larger than %d bytes", MaxBytes)
	}
	if bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")) || bytes.HasPrefix(raw, []byte("\xfe\xff")) || bytes.HasPrefix(raw, []byte("\xff\xfe")) {
		return nil, errors.New("starts with a byte-order mark; write it as UTF-8 without one")
	}
	// yaml.v3 also breaks lines at a lone CR, NEL, LS and PS; only LF and
	// CRLF are admitted, so source positions are unambiguous.
	if bytes.Contains(bytes.ReplaceAll(raw, []byte("\r\n"), nil), []byte("\r")) ||
		bytes.Contains(raw, []byte("\u0085")) || bytes.Contains(raw, []byte("\u2028")) || bytes.Contains(raw, []byte("\u2029")) {
		return nil, errors.New("uses a line break other than LF or CRLF")
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("empty")
		}
		return nil, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one YAML document")
	}
	c := converter{lines: sourceLines(raw)}
	value, err := c.toJSON(&doc, 0)
	if err != nil {
		return nil, err
	}
	val, err := records.NewValidator()
	if err != nil {
		return nil, err
	}
	if err := val.Validate(records.SchemaProject, value); err != nil {
		return nil, fmt.Errorf("does not match the project schema: %v", err)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var p Project
	if err := json.Unmarshal(canonical, &p); err != nil {
		return nil, err
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	return &p, nil
}

// check applies the rules the schema cannot state.
func (p *Project) check() error {
	names := map[string]bool{}
	for _, t := range p.Targets {
		if names[t.Name] {
			return fmt.Errorf("target %s is listed twice", t.Name)
		}
		names[t.Name] = true
		// A file reached through two sources would be listed twice.
		for i, a := range t.Seeds.Sources {
			for j, b := range t.Seeds.Sources {
				if i != j && strings.HasPrefix(b, a+"/") {
					return fmt.Errorf("target %s: seed source %s is inside seed source %s", t.Name, b, a)
				}
			}
		}
	}
	for name, prof := range p.Profiles {
		for _, t := range prof.Targets {
			if !names[t] {
				return fmt.Errorf("profile %s names target %s, which is not defined", name, t)
			}
		}
		seen := map[string]bool{}
		for _, c := range prof.Requires {
			if seen[c.Control] {
				return fmt.Errorf("profile %s requires %s twice", name, c.Control)
			}
			seen[c.Control] = true
		}
	}
	return nil
}

// converter turns the admitted YAML subset into JSON values. It keeps the
// source lines to see explicit tags that yaml.v3 does not report.
type converter struct{ lines [][]rune }

func sourceLines(raw []byte) [][]rune {
	var out [][]rune
	for _, l := range strings.Split(string(raw), "\n") {
		out = append(out, []rune(l))
	}
	return out
}

// tagged reports whether the source at the node's position starts with a
// tag. yaml.v3 places a node at its first property, so a tag, including
// the non-specific "!" that it does not mark as tagged, starts there.
func (c converter) tagged(n *yaml.Node) bool {
	if n.Line < 1 || n.Line > len(c.lines) {
		return false
	}
	l := c.lines[n.Line-1]
	return n.Column >= 1 && n.Column <= len(l) && l[n.Column-1] == '!'
}

// toJSON converts the admitted YAML subset to the value encoding/json would
// decode, with integers as float64 within ±(2^53 − 1).
func (c converter) toJSON(n *yaml.Node, depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("line %d: nested more than %d levels", n.Line, maxDepth)
	}
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return nil, fmt.Errorf("line %d: anchors and aliases are not admitted", n.Line)
	}
	if n.Kind != yaml.DocumentNode && (n.Style&yaml.TaggedStyle != 0 || c.tagged(n)) {
		return nil, fmt.Errorf("line %d: explicit tags are not admitted", n.Line)
	}
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) != 1 {
			return nil, errors.New("empty")
		}
		return c.toJSON(n.Content[0], depth)
	case yaml.MappingNode:
		out := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || k.Anchor != "" || k.Style&yaml.TaggedStyle != 0 || c.tagged(k) {
				if k.Tag == "!!merge" {
					return nil, fmt.Errorf("line %d: merge keys are not admitted", k.Line)
				}
				return nil, fmt.Errorf("line %d: a mapping key must be a plain string", k.Line)
			}
			if _, dup := out[k.Value]; dup {
				return nil, fmt.Errorf("line %d: key %s is repeated", k.Line, strconv.Quote(k.Value))
			}
			v, err := c.toJSON(n.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			out[k.Value] = v
		}
		return out, nil
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, item := range n.Content {
			v, err := c.toJSON(item, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!str":
			return n.Value, nil
		case "!!bool":
			var b bool
			if err := n.Decode(&b); err != nil {
				return nil, err
			}
			return b, nil
		case "!!null":
			return nil, nil
		case "!!int":
			// Only a plain decimal spelling: YAML readers disagree on
			// 01024 (octal in YAML 1.1), +5 and 0x10, so they are refused.
			if !decimal.MatchString(n.Value) {
				return nil, fmt.Errorf("line %d: %s is not a decimal integer within ±(2^53 - 1)", n.Line, strconv.Quote(n.Value))
			}
			i, err := strconv.ParseInt(n.Value, 10, 64)
			if err != nil || i > 1<<53-1 || i < -(1<<53-1) {
				return nil, fmt.Errorf("line %d: %s is not a decimal integer within ±(2^53 - 1)", n.Line, strconv.Quote(n.Value))
			}
			return float64(i), nil
		}
		return nil, fmt.Errorf("line %d: a %s value is not admitted; quote it if it is a string", n.Line, n.Tag)
	}
	return nil, fmt.Errorf("line %d: unsupported YAML node", n.Line)
}
