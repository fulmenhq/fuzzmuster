package plan

import (
	"fmt"
	"strings"

	"github.com/fulmenhq/fuzzmuster/internal/records"
)

// maxMicros is the durable-runner/v0 duration ceiling.
const maxMicros = 1<<53 - 1

var units = []struct {
	letter byte
	micros int64
	prefix string
}{
	{'S', 1_000_000, "PT"},
	{'M', 60 * 1_000_000, "PT"},
	{'H', 3600 * 1_000_000, "PT"},
	{'D', 86400 * 1_000_000, "P"},
	{'W', 7 * 86400 * 1_000_000, "P"},
}

// multiply returns per × n as a durable-runner/v0 duration, computed in
// exact integer microseconds and written as one component in the smallest
// unit per uses: PT1H × 3 is PT3H, PT30M × 3 is PT90M and PT1H30M × 3 is
// PT270M. A product past the ceiling is refused.
func multiply(per string, n int64) (string, error) {
	us, err := records.Micros(per)
	if err != nil {
		return "", invalid("budget: %v", err)
	}
	if n < 1 {
		return "", invalid("no jobs to budget")
	}
	if us > maxMicros/n {
		return "", invalid("budget %s for %d jobs exceeds 2^53 - 1 microseconds", quote(per), n)
	}
	total := us * n
	// The grammar puts M only after T, so a letter's presence names its unit.
	for _, u := range units {
		if !strings.Contains(per, string(u.letter)) {
			continue
		}
		var out string
		if u.letter == 'S' && total%u.micros != 0 {
			frac := strings.TrimRight(fmt.Sprintf("%06d", total%u.micros), "0")
			out = fmt.Sprintf("PT%d.%sS", total/u.micros, frac)
		} else {
			out = fmt.Sprintf("%s%d%c", u.prefix, total/u.micros, u.letter)
		}
		if back, err := records.Micros(out); err != nil || back != total {
			return "", invalid("budget total %s does not round-trip", out)
		}
		return out, nil
	}
	return "", invalid("budget %s has no unit", quote(per))
}
