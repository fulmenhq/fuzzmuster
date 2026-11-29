package canonjson

import (
	"errors"
	"strings"
	"testing"
)

func TestParseAdmitsTheV0Subset(t *testing.T) {
	for in, canonical := range map[string]string{
		`{"b": 1, "a": [true, null, "x"]}`: `{"a":[true,null,"x"],"b":1}`,
		`{"n": 9007199254740991}`:          `{"n":9007199254740991}`,
		`{"n": -9007199254740991}`:         `{"n":-9007199254740991}`,
		`{"n": -0}`:                        `{"n":0}`,
		`{"s": "<é>"}`:                     `{"s":"<é>"}`,
		`{"z": 0, "a": {"y": 1, "x": 2}}`:  `{"a":{"x":2,"y":1},"z":0}`,
	} {
		doc, err := Parse([]byte(in), 1<<10)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if string(doc.Canonical) != canonical {
			t.Errorf("%s: canonical %s, want %s", in, doc.Canonical, canonical)
		}
		if doc.Digest != ByteDigest([]byte(canonical)) {
			t.Errorf("%s: digest is not sha256 of the canonical bytes", in)
		}
	}
}

// canonprims refuses duplicate names and unrepresentable integers itself;
// the rest of these are refused by the subset check before any digest is returned.
func TestParseRefusesOutsideTheSubset(t *testing.T) {
	for _, in := range []string{
		`{"a":1,"a":2}`,
		`{"n":9007199254740992}`,
		`{"n":-9007199254740992}`,
		`{"n":9007199254740993}`,
		`{"n":1.0}`,
		`{"n":1e2}`,
		`{"n":1.5}`,
		`{"n":1E0}`,
		`{"n":99999999999999999999}`,
		`not json`,
		`{"a":1}{"b":2}`,
		"{\"s\":\"\xff\"}",
		strings.Repeat("[", 65) + strings.Repeat("]", 65),
	} {
		if _, err := Parse([]byte(in), 1<<10); !errors.Is(err, ErrOutsideDomain) {
			t.Errorf("%q: err = %v, want a refusal", in, err)
		}
	}
	if _, err := Parse([]byte(`{"a":"`+strings.Repeat("x", 100)+`"}`), 64); !errors.Is(err, ErrOutsideDomain) {
		t.Errorf("oversize input admitted: %v", err)
	}
}

// The task id example: sha256(JCS({"authority": A, "invocation_key": K, "v": 0})).
func TestDigestOfBuiltValue(t *testing.T) {
	got, err := Digest(map[string]any{"v": 0, "invocation_key": "k", "authority": "a<b"})
	if err != nil {
		t.Fatal(err)
	}
	if want := ByteDigest([]byte(`{"authority":"a<b","invocation_key":"k","v":0}`)); got != want {
		t.Errorf("Digest = %s, want %s", got, want)
	}
	if _, err := Digest(map[string]any{"n": 1.5}); err == nil {
		t.Error("a fraction was admitted")
	}
}
