//go:build !unix

package verify

import "errors"

func mkfifo(string) error { return errors.New("not supported") }
