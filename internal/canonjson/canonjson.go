// Package canonjson is the only place fuzzmuster canonicalises JSON. It gives
// the document digest (SHA-256 over the RFC 8785 bytes) and the byte digest
// used by the v0 records, and it admits only the JSON subset the v0 formats
// use. The canonicalisation itself comes from canonprims.
package canonjson

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"

	"github.com/3leaps/canonprims/canon"
)

// MaxSafeInteger is the largest integer the v0 formats admit, 2^53 - 1.
const MaxSafeInteger = 1<<53 - 1

// maxDepth bounds nesting; the v0 documents need fewer than 16 levels.
const maxDepth = 64

// ErrOutsideDomain wraps every refusal of an input: not JSON, not I-JSON,
// a duplicate member name, a number outside the admitted subset, too deep or
// too large.
var ErrOutsideDomain = errors.New("outside the admitted JSON subset")

// integer is the only number literal admitted: no fraction and no exponent.
var integer = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// Document is an admitted JSON text: its decoded value, its canonical bytes
// and its document digest.
type Document struct {
	Value     any
	Canonical []byte
	Digest    string
}

// Parse admits raw if it is a JSON text in the v0 subset of at most maxBytes
// bytes, and returns its value, canonical bytes and document digest.
//
// The subset is I-JSON with no duplicate member names, where every number is
// an integer literal within +/-(2^53 - 1). canonprims refuses duplicate
// names and integers that binary64 cannot represent, but it admits 2^53,
// larger exactly representable integers, fractions and exponents, which are
// valid RFC 8785 input. Those are refused here, before any digest is
// returned, so a digest never depends on how a number was rounded or
// spelled.
func Parse(raw []byte, maxBytes int) (Document, error) {
	if len(raw) > maxBytes {
		return Document{}, fmt.Errorf("%w: %d bytes exceeds the %d byte limit", ErrOutsideDomain, len(raw), maxBytes)
	}
	limits := canon.DefaultLimits()
	limits.MaxBytes = maxBytes
	limits.MaxDepth = maxDepth
	out, err := canon.Canonicalize(canon.JCS, raw, limits)
	if err != nil {
		return Document{}, fmt.Errorf("%w: %v", ErrOutsideDomain, err)
	}
	if err := checkNumbers(raw); err != nil {
		return Document{}, err
	}
	var v any
	if err := json.Unmarshal(out, &v); err != nil {
		return Document{}, fmt.Errorf("%w: %v", ErrOutsideDomain, err)
	}
	sum := sha256.Sum256(out)
	return Document{Value: v, Canonical: out, Digest: "sha256:" + hex.EncodeToString(sum[:])}, nil
}

// checkNumbers refuses any number token that is not an integer literal within
// the safe range. raw has already been accepted by the canonicaliser, so it
// is well-formed JSON.
func checkNumbers(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrOutsideDomain, err)
		}
		n, ok := tok.(json.Number)
		if !ok {
			continue
		}
		s := string(n)
		if !integer.MatchString(s) {
			return fmt.Errorf("%w: number %q is not an integer literal", ErrOutsideDomain, s)
		}
		i, err := strconv.ParseInt(s, 10, 64)
		if err != nil || i > MaxSafeInteger || i < -MaxSafeInteger {
			return fmt.Errorf("%w: integer %s is outside +/-(2^53 - 1)", ErrOutsideDomain, s)
		}
	}
}

// Digest returns the document digest of a value built in memory, such as the
// identity documents of the task and attempt ids. The value must be in the
// admitted subset.
func Digest(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	doc, err := Parse(raw, len(raw))
	if err != nil {
		return "", err
	}
	return doc.Digest, nil
}

// ByteDigest returns the byte digest of data: sha256 over the exact bytes.
func ByteDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
