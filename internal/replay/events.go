// Package replay runs a trusted replay plan's go-native targets and writes
// the result bundle. See docs/design/replay-runner.md.
package replay

import (
	"bytes"
	"crypto/sha256"
	"strings"
)

// Limits on what the event parser keeps (design § Counting cases).
const (
	// MaxEventBytes is the longest marked event read. A longer one makes the
	// job's evidence unavailable.
	MaxEventBytes = 64 << 10
	// MaxCaseNames is how many distinct case names are tracked. Beyond it,
	// evidence is unavailable.
	MaxCaseNames = 2_000_000
	// MaxFailEntries is how many fail entries an attempt lists at most.
	MaxFailEntries = 1000
	// MaxRunning and MaxRunningBytes bound the cases tracked as started
	// without a verdict. Beyond either, which cases are in flight is no
	// longer known and evidence is unavailable.
	MaxRunning      = 4096
	MaxRunningBytes = 4 << 20
)

// marker is the byte the Go testing package writes before each of its own
// events when run with -test.v=test2json.
const marker = 0x16

// Final is the target's final line.
type Final int

const (
	FinalNone Final = iota
	FinalPass
	FinalFail
)

// Stream reads a test binary's stdout as it is written and records the
// facts the outcome depends on. Output that is not a marked event is
// ignored; the caller keeps it in the private log only. Stream is an
// io.Writer that never fails, so the harness is never blocked by it.
type Stream struct {
	entry string // the fuzz target's entry name, e.g. FuzzParse

	inEvent  bool
	overlong bool
	buf      []byte

	// What the stream showed.
	final        Final
	entryVerdict string // "", "PASS", "FAIL" or "SKIP"
	run, failed  int64
	failNames    []string // names of failed cases, in order, at most MaxFailEntries
	lastCaseFail bool     // the last case verdict read was FAIL
	lastCaseName string
	running      map[string]bool // cases started or continued, not paused, with no verdict
	runningBytes int
	runningLost  bool // the running set overflowed; which cases are in flight is unknown
	seen         map[[32]byte]struct{}
	unavailable  bool
}

// giveUp makes the evidence unavailable and stops keeping case names, which
// are then never published. The counts are still kept.
func (s *Stream) giveUp() {
	s.unavailable = true
	s.seen = nil
}

// NewStream returns a Stream for the named entry.
func NewStream(entry string) *Stream {
	return &Stream{entry: entry, running: map[string]bool{}, seen: map[[32]byte]struct{}{}}
}

// Write consumes harness stdout. It always reports the whole of p as written.
func (s *Stream) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		if !s.inEvent {
			i := bytes.IndexByte(p, marker)
			if i < 0 {
				break
			}
			p = p[i+1:]
			s.inEvent, s.overlong, s.buf = true, false, s.buf[:0]
			continue
		}
		// Inside an event: it ends at a newline, or at the next marker.
		i := bytes.IndexAny(p, "\n\x16")
		chunk := p
		if i >= 0 {
			chunk = p[:i]
		}
		s.append(chunk)
		if i < 0 {
			break
		}
		s.endEvent()
		if p[i] == marker {
			s.inEvent, s.overlong, s.buf = true, false, s.buf[:0]
		}
		p = p[i+1:]
	}
	return n, nil
}

func (s *Stream) append(b []byte) {
	if s.overlong {
		return
	}
	if len(s.buf)+len(b) > MaxEventBytes {
		s.overlong = true
		s.giveUp()
		s.buf = s.buf[:0]
		return
	}
	s.buf = append(s.buf, b...)
}

// Close processes an event that was not ended by a newline.
func (s *Stream) Close() {
	if s.inEvent {
		s.endEvent()
	}
}

func (s *Stream) endEvent() {
	s.inEvent = false
	if s.overlong {
		return
	}
	s.event(strings.TrimRight(string(s.buf), "\r"))
}

// event interprets one marked event line.
func (s *Stream) event(line string) {
	switch {
	case line == "PASS":
		s.final = FinalPass
	case line == "FAIL":
		s.final = FinalFail
	case strings.HasPrefix(line, "=== RUN   "):
		s.start(line[len("=== RUN   "):])
	case strings.HasPrefix(line, "=== CONT  "):
		s.start(line[len("=== CONT  "):])
	case strings.HasPrefix(line, "=== PAUSE "):
		if name, ok := s.caseName(line[len("=== PAUSE "):]); ok {
			s.stopped(name)
		}
	case strings.HasPrefix(line, "--- PASS: "):
		s.verdict("PASS", line[len("--- PASS: "):])
	case strings.HasPrefix(line, "--- FAIL: "):
		s.verdict("FAIL", line[len("--- FAIL: "):])
	case strings.HasPrefix(line, "--- SKIP: "):
		s.verdict("SKIP", line[len("--- SKIP: "):])
	}
}

// caseName returns the case name when test names a direct child of the
// entry. Nested subtests belong to their case and are not cases.
func (s *Stream) caseName(test string) (string, bool) {
	rest, ok := strings.CutPrefix(test, s.entry+"/")
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	return rest, true
}

func (s *Stream) start(test string) {
	name, ok := s.caseName(test)
	if !ok || s.runningLost || s.running[name] {
		return
	}
	if len(s.running) >= MaxRunning || s.runningBytes+len(name) > MaxRunningBytes {
		s.runningLost = true
		s.running, s.runningBytes = map[string]bool{}, 0
		s.giveUp()
		return
	}
	s.running[name] = true
	s.runningBytes += len(name)
}

// stopped removes a case from the running set.
func (s *Stream) stopped(name string) {
	if s.running[name] {
		delete(s.running, name)
		s.runningBytes -= len(name)
	}
}

// verdict handles a "--- <kind>: <test> (<duration>)" line.
func (s *Stream) verdict(kind, rest string) {
	test := rest
	if i := strings.LastIndex(rest, " ("); i >= 0 {
		test = rest[:i]
	}
	if test == s.entry {
		s.entryVerdict = kind
		return
	}
	name, ok := s.caseName(test)
	if !ok {
		return
	}
	s.stopped(name)
	switch {
	case s.unavailable:
	case len(s.seen) >= MaxCaseNames:
		s.giveUp()
	default:
		d := sha256.Sum256([]byte(name))
		if _, dup := s.seen[d]; dup {
			// The cases can no longer be told apart.
			s.giveUp()
		} else {
			s.seen[d] = struct{}{}
		}
	}
	s.run++
	s.lastCaseName = name
	s.lastCaseFail = kind == "FAIL"
	if kind == "FAIL" {
		s.failed++
		if len(s.failNames) < MaxFailEntries {
			s.failNames = append(s.failNames, name)
		}
	}
}
