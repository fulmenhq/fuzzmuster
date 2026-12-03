package replay

import (
	"bytes"
	"testing"
)

func TestCapWriter(t *testing.T) {
	var b bytes.Buffer
	w := newCapWriter(&b, 5)
	for _, s := range []string{"abc", "defg", "hij"} {
		if n, err := w.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}
	if b.String() != "abcde" {
		t.Fatalf("kept %q", b.String())
	}
}
