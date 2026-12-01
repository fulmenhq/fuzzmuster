// SPDX-License-Identifier: MIT OR Apache-2.0

// Package kv is a small, synthetic key=value line parser used as the
// fuzzmuster replay example. It is not a real library.
package kv

import (
	"errors"
	"strings"
)

// ErrNoKey is returned for a line without a key.
var ErrNoKey = errors.New("kv: no key")

// Parse splits a line into a key and a value at the first '='. In strict
// mode the key must be non-empty and contain no space.
func Parse(line string, strict bool) (key, value string, err error) {
	key, value, found := strings.Cut(line, "=")
	if !found {
		value = ""
	}
	if strict && (key == "" || strings.ContainsAny(key, " \t")) {
		return "", "", ErrNoKey
	}
	return key, value, nil
}

// Render joins a key and a value into a line.
func Render(key, value string) string {
	return key + "=" + value
}
