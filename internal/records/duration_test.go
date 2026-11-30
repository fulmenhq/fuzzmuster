package records

import (
	"strings"
	"testing"
)

func TestMicros(t *testing.T) {
	for in, want := range map[string]int64{
		"PT10S":         10_000_000,
		"PT1H":          3_600_000_000,
		"PT60M":         3_600_000_000,
		"PT1H30M":       5_400_000_000,
		"PT12M30S":      750_000_000,
		"PT0.5S":        500_000,
		"PT0.000001S":   1,
		"PT1M0.25S":     60_250_000,
		"P1D":           86_400_000_000,
		"P1DT1H":        90_000_000_000,
		"P2W":           1_209_600_000_000,
		"PT0S":          0,
		"PT2501999792S": 2_501_999_792_000_000,
	} {
		got, err := Micros(in)
		if err != nil || got != want {
			t.Errorf("Micros(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
}

func TestMicrosRefuses(t *testing.T) {
	for _, in := range []string{
		"", "P", "PT", "P1DT", "1H", "PT1", "PT1.5H", "PT1.S", "PT0.0000001S",
		"PT1S1M", "PT1H1H", "P1W1D", "P1.5D", "PTT1H", "P1Y", "P1M", "pt1h",
		"PT9007199255S",        // past 2^53 - 1 microseconds
		"PT99999999999999999H", // digit overflow
		"PT1H ", "P1T1S", "P0.5T1S", "PT1T", "P1DTT1S",
	} {
		if got, err := Micros(in); err == nil {
			t.Errorf("Micros(%q) = %d, want a refusal", in, got)
		}
	}
}

// A refusal quotes a value of at most 64 bytes, and does not echo a longer
// one.
func TestMicrosRefusalMessages(t *testing.T) {
	for in, want := range map[string]string{
		"PT1X":                        `not a durable-runner/v0 duration: "PT1X"`,
		"P" + strings.Repeat("1", 99): "not a durable-runner/v0 duration: longer than 64 bytes",
	} {
		if _, err := Micros(in); err == nil || err.Error() != want {
			t.Errorf("Micros(%.10q...) = %v, want %q", in, err, want)
		}
	}
}
