package replay

import (
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ev marks one event line as the Go testing package does under
// -test.v=test2json.
func ev(line string) string { return "\x16" + line + "\n" }

// feed writes s to a Stream for FuzzX in chunks of the given size, so events
// split across writes are exercised.
func feed(s string, chunk int) Facts {
	st := NewStream("FuzzX")
	for len(s) > 0 {
		n := min(chunk, len(s))
		if w, err := st.Write([]byte(s[:n])); w != n || err != nil {
			panic("Write must accept everything")
		}
		s = s[n:]
	}
	st.Close()
	f := st.Facts()
	sort.Strings(f.Running)
	return f
}

// The shapes below are the streams go1.27 writes for these harnesses (see
// the design's § Counting cases), including output a test prints without a
// final newline, which puts the next marker mid-line.
var (
	streamPass = ev("=== RUN   FuzzX") +
		ev("=== RUN   FuzzX/seed#0") + "partial" + ev("--- PASS: FuzzX/seed#0 (0.00s)") +
		ev("=== NAME  FuzzX") +
		ev("=== RUN   FuzzX/seed#1") + "partial" + ev("--- PASS: FuzzX/seed#1 (0.00s)") +
		ev("=== NAME  FuzzX") +
		ev("--- PASS: FuzzX (0.00s)") + ev("=== NAME  ") + ev("PASS")

	streamFail = ev("=== RUN   FuzzX") +
		ev("=== RUN   FuzzX/seed#0") + ev("--- PASS: FuzzX/seed#0 (0.00s)") +
		ev("=== RUN   FuzzX/seed#1") + "    p_test.go:9: boom\n" + ev("--- FAIL: FuzzX/seed#1 (0.00s)") +
		ev("=== RUN   FuzzX/seed#2") + ev("--- PASS: FuzzX/seed#2 (0.00s)") +
		ev("--- FAIL: FuzzX (0.00s)") + ev("=== NAME  ") + ev("FAIL")

	// A panic or os.Exit(0) in a case: the case's FAIL, the entry's FAIL,
	// then nothing.
	streamPanic = ev("=== RUN   FuzzX") +
		ev("=== RUN   FuzzX/seed#0") + ev("--- PASS: FuzzX/seed#0 (0.00s)") +
		ev("=== RUN   FuzzX/seed#1") + "partial" + ev("--- FAIL: FuzzX/seed#1 (0.00s)") +
		ev("--- FAIL: FuzzX (0.00s)")

	// os.Exit(1) in a case: the case started and never reached a verdict.
	streamExit = ev("=== RUN   FuzzX") + ev("=== RUN   FuzzX/seed#0") + ev("--- PASS: FuzzX/seed#0 (0.00s)") +
		ev("=== RUN   FuzzX/seed#1")
)

func TestStreamPass(t *testing.T) {
	for _, chunk := range []int{1, 3, 7, 1 << 20} {
		f := feed(streamPass, chunk)
		if f.Final != FinalPass || f.EntryVerdict != "PASS" || f.Run != 2 || f.Failed != 0 ||
			f.LastCaseFail || len(f.Running) != 0 || f.Unavailable {
			t.Fatalf("chunk %d: %+v", chunk, f)
		}
	}
}

func TestStreamFail(t *testing.T) {
	f := feed(streamFail, 5)
	if f.Final != FinalFail || f.EntryVerdict != "FAIL" || f.Run != 3 || f.Failed != 1 ||
		!reflect.DeepEqual(f.FailNames, []string{"seed#1"}) || f.LastCaseFail {
		t.Fatalf("%+v", f)
	}
}

func TestStreamPanic(t *testing.T) {
	f := feed(streamPanic, 4)
	if f.Final != FinalNone || f.EntryVerdict != "FAIL" || f.Run != 2 || f.Failed != 1 ||
		!f.LastCaseFail || len(f.Running) != 0 {
		t.Fatalf("%+v", f)
	}
}

func TestStreamExitInCase(t *testing.T) {
	f := feed(streamExit, 2)
	if f.Final != FinalNone || f.Run != 1 || !reflect.DeepEqual(f.Running, []string{"seed#1"}) {
		t.Fatalf("%+v", f)
	}
}

// Unmarked lines that look like events are the test's own output.
func TestStreamIgnoresUnmarked(t *testing.T) {
	s := ev("=== RUN   FuzzX/seed#0") + "--- FAIL: FuzzX/seed#9 (0.00s)\nFAIL\n" +
		ev("--- PASS: FuzzX/seed#0 (0.00s)") + ev("PASS")
	f := feed(s, 6)
	if f.Run != 1 || f.Failed != 0 || f.Final != FinalPass {
		t.Fatalf("%+v", f)
	}
}

// Nested subtests belong to their case; other targets are not cases.
func TestStreamCasesAreDirectChildren(t *testing.T) {
	s := ev("=== RUN   FuzzX/seed#0") + ev("=== RUN   FuzzX/seed#0/sub") +
		ev("--- FAIL: FuzzX/seed#0/sub (0.00s)") + ev("--- FAIL: FuzzX/seed#0 (0.00s)") +
		ev("--- PASS: FuzzXY/seed#1 (0.00s)") + ev("--- FAIL: FuzzX (0.00s)") + ev("FAIL")
	f := feed(s, 9)
	if f.Run != 1 || f.Failed != 1 {
		t.Fatalf("%+v", f)
	}
}

// t.Parallel: every case starts and pauses, then each continues in turn.
func TestStreamPauseAndCont(t *testing.T) {
	s := ev("=== RUN   FuzzX/seed#0") + ev("=== PAUSE FuzzX/seed#0") +
		ev("=== RUN   FuzzX/seed#1") + ev("=== PAUSE FuzzX/seed#1")
	if f := feed(s, 3); len(f.Running) != 0 {
		t.Fatalf("paused cases counted as running: %+v", f)
	}
	s += ev("=== CONT  FuzzX/seed#0")
	if f := feed(s, 3); !reflect.DeepEqual(f.Running, []string{"seed#0"}) {
		t.Fatalf("%+v", f)
	}
}

// A repeated name, as from a corpus file named like an f.Add seed.
func TestStreamRepeatedName(t *testing.T) {
	s := ev("--- PASS: FuzzX/seed#0 (0.00s)") + ev("--- PASS: FuzzX/seed#0 (0.00s)") + ev("PASS")
	if f := feed(s, 4); !f.Unavailable || f.Run != 2 {
		t.Fatalf("%+v", f)
	}
}

func TestStreamOverlongEvent(t *testing.T) {
	s := "\x16--- PASS: FuzzX/" + strings.Repeat("a", MaxEventBytes) + " (0.00s)\n" + ev("PASS")
	if f := feed(s, 4096); !f.Unavailable || f.Run != 0 || f.Final != FinalPass {
		t.Fatalf("%+v", f)
	}
}

// An event cut short by the end of output is still read.
func TestStreamUnterminatedEvent(t *testing.T) {
	if f := feed(ev("--- PASS: FuzzX/seed#0 (0.00s)")+"\x16PASS", 2); f.Final != FinalPass || f.Run != 1 {
		t.Fatalf("%+v", f)
	}
}

func TestStreamFailEntriesBounded(t *testing.T) {
	var b strings.Builder
	for i := range MaxFailEntries + 5 {
		b.WriteString(ev("--- FAIL: FuzzX/seed#" + strconv.Itoa(i) + " (0.00s)"))
	}
	f := feed(b.String(), 1<<16)
	if f.Failed != MaxFailEntries+5 || len(f.FailNames) != MaxFailEntries || f.FailNames[0] != "seed#0" {
		t.Fatalf("failed %d, names %d", f.Failed, len(f.FailNames))
	}
}

// Started cases with no verdict are bounded: past the bound, which cases are
// in flight is unknown (reported as more than one, unnamed) and evidence is
// unavailable, while verdicts are still counted.
func TestStreamRunningBounded(t *testing.T) {
	var b strings.Builder
	for i := range MaxRunning + 10 {
		b.WriteString(ev("=== RUN   FuzzX/c" + strconv.Itoa(i)))
	}
	b.WriteString(ev("--- PASS: FuzzX/c0 (0.00s)"))
	f := feed(b.String(), 4096)
	if !f.Unavailable || len(f.Running) != 2 || f.Running[0] != "" || f.Run != 1 {
		t.Fatalf("unavailable %v running %d run %d", f.Unavailable, len(f.Running), f.Run)
	}
	// Byte bound: few cases with long names.
	long := strings.Repeat("n", MaxEventBytes-64)
	b.Reset()
	for i := range MaxRunningBytes/len(long) + 2 {
		b.WriteString(ev("=== RUN   FuzzX/" + long + strconv.Itoa(i)))
	}
	if f := feed(b.String(), 1<<16); !f.Unavailable || len(f.Running) != 2 {
		t.Fatalf("byte bound: unavailable %v running %d", f.Unavailable, len(f.Running))
	}
	// Within the bounds, a PAUSE and a verdict free their entries.
	b.Reset()
	for range 3 {
		for i := range MaxRunning {
			b.WriteString(ev("=== RUN   FuzzX/c" + strconv.Itoa(i)))
			b.WriteString(ev("=== PAUSE FuzzX/c" + strconv.Itoa(i)))
		}
	}
	if f := feed(b.String(), 4096); f.Unavailable || len(f.Running) != 0 {
		t.Fatalf("paused cases: unavailable %v running %d", f.Unavailable, len(f.Running))
	}
}

// SKIP reaches a verdict: it counts in run, not in failed (design § Counting
// cases).
func TestStreamSkipCountsAsRun(t *testing.T) {
	s := ev("=== RUN   FuzzX") +
		ev("=== RUN   FuzzX/seed#0") + ev("--- SKIP: FuzzX/seed#0 (0.00s)") +
		ev("=== RUN   FuzzX/seed#1") + ev("--- PASS: FuzzX/seed#1 (0.00s)") +
		ev("=== RUN   FuzzX/seed#2") + ev("--- SKIP: FuzzX/seed#2 (0.00s)") +
		ev("--- PASS: FuzzX (0.00s)") + ev("PASS")
	f := feed(s, 5)
	if f.Run != 3 || f.Failed != 0 || len(f.Running) != 0 || f.Final != FinalPass {
		t.Fatalf("%+v", f)
	}
}

// A marker can follow a test's own output on the same line; only the text
// from the marker is an event, so event-like text before it is ignored.
func TestStreamMarkerMidLine(t *testing.T) {
	s := ev("=== RUN   FuzzX") +
		"--- FAIL: FuzzX/seed#9 (0.00s)" + ev("=== RUN   FuzzX/seed#0") +
		"=== RUN   FuzzX/seed#8" + ev("--- PASS: FuzzX/seed#0 (0.00s)") +
		ev("--- PASS: FuzzX (0.00s)") + "FAIL" + ev("PASS")
	for _, chunk := range []int{1, 4, 1 << 20} {
		f := feed(s, chunk)
		if f.Run != 1 || f.Failed != 0 || len(f.Running) != 0 || f.Final != FinalPass || f.EntryVerdict != "PASS" {
			t.Fatalf("chunk %d: %+v", chunk, f)
		}
	}
}
