// Package outfile writes a new output file without ever replacing one.
package outfile

import (
	"crypto/rand"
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
	tmp, err := createTemp(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	p := &Pending{Path: path, temp: tmp.Name()}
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
	if err := remove(p.temp); err != nil {
		return &LeftoverError{p.temp, err}
	}
	return nil
}

// Discard removes the temporary file of an output not published.
func (p *Pending) Discard() error {
	if err := remove(p.temp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the temporary file %s could not be removed: %v", p.temp, err)
	}
	return nil
}

// createTemp creates a new, empty file in dir under a random name, with
// mode 0666 less the process umask: the mode any file the user creates
// would have. (os.CreateTemp always makes 0600.)
func createTemp(dir string) (*os.File, error) {
	for range 16 {
		f, err := os.OpenFile(filepath.Join(dir, ".fuzzmuster-"+rand.Text()+".tmp"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666)
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
	}
	return nil, errors.New("no unused temporary file name was found")
}

// remove is os.Remove; tests replace it to make a removal fail.
var remove = os.Remove

// Create prepares and publishes one output.
func Create(path string, data []byte) error {
	p, err := Prepare(path, data)
	if err != nil {
		return err
	}
	return p.Publish()
}
