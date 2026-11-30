// Package outfile writes a new output file without ever replacing one.
package outfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrExists means the output file already exists. Nothing was written.
var ErrExists = errors.New("already exists; fuzzmuster never replaces an output file")

// LeftoverError means the output was written, but the temporary file it was
// written through could not be removed.
type LeftoverError struct {
	Temp string
	Err  error
}

func (e *LeftoverError) Error() string {
	return fmt.Sprintf("written, but the temporary file %s could not be removed: %v", e.Temp, e.Err)
}

func (e *LeftoverError) Unwrap() error { return e.Err }

// Pending is an output whose bytes are written and synced to a temporary
// file in the destination's directory, not yet published.
type Pending struct {
	Path string
	temp string
}

// Prepare writes data to a temporary file next to path. Nothing is
// published; on error the temporary file is removed.
func Prepare(path string, data []byte) (*Pending, error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".fuzzmuster-*.tmp")
	if err != nil {
		return nil, err
	}
	p := &Pending{Path: path, temp: tmp.Name()}
	// Outputs are meant to be shared or committed: readable by all, as a
	// file created with the usual umask would be. CreateTemp makes 0600.
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		_ = p.Discard()
		return nil, err
	}
	fail := func(err error) (*Pending, error) {
		_ = tmp.Close()
		if rmErr := p.Discard(); rmErr != nil {
			return nil, fmt.Errorf("%w (%v)", err, rmErr)
		}
		return nil, err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	return p, nil
}

// Publish links the prepared bytes to the destination in one step that
// fails if the name exists, so an existing file is never replaced, even by
// a concurrent writer, and the destination never holds a partial file. The
// temporary file is then removed. A *LeftoverError means the destination
// was written; any other error means it was not, and the temporary file is
// removed.
func (p *Pending) Publish() error {
	if err := os.Link(p.temp, p.Path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			err = ErrExists
		}
		if rmErr := p.Discard(); rmErr != nil {
			return fmt.Errorf("%w (%v)", err, rmErr)
		}
		return err
	}
	if err := os.Remove(p.temp); err != nil {
		return &LeftoverError{p.temp, err}
	}
	return nil
}

// Discard removes the temporary file of an output not published.
func (p *Pending) Discard() error {
	if err := os.Remove(p.temp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the temporary file %s could not be removed: %v", p.temp, err)
	}
	return nil
}

// Create prepares and publishes one output.
func Create(path string, data []byte) error {
	p, err := Prepare(path, data)
	if err != nil {
		return err
	}
	return p.Publish()
}
