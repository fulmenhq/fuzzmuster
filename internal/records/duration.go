package records

import (
	"errors"
	"fmt"
)

// maxMicros is the durable-runner/v0 ceiling for a duration: the largest
// safe integer, in microseconds.
const maxMicros = 1<<53 - 1

var errDuration = errors.New("not a durable-runner/v0 duration")

// Micros evaluates a durable-runner/v0 duration (the fixed-unit ISO 8601
// subset: W, D, H, M and S, up to six fractional digits on seconds) as exact
// integer microseconds. A value past 2^53 - 1 microseconds is refused.
func Micros(s string) (int64, error) {
	if len(s) > 64 {
		// Not echoed: a diagnostic quotes only what it can bound.
		return 0, fmt.Errorf("%w: longer than 64 bytes", errDuration)
	}
	if len(s) < 3 || s[0] != 'P' {
		return 0, fmt.Errorf("%w: %q", errDuration, s)
	}
	p := &durParser{s: s, i: 1}
	if err := p.parse(); err != nil {
		return 0, fmt.Errorf("%w: %q", err, s)
	}
	return p.total, nil
}

type durParser struct {
	s     string
	i     int
	total int64
}

const (
	second = int64(1_000_000)
	minute = 60 * second
	hour   = 60 * minute
	day    = 24 * hour
	week   = 7 * day
)

func (p *durParser) parse() error {
	if p.s[p.i] == 'T' {
		p.i++
		return p.timePart()
	}
	n, frac, unit, err := p.component()
	if err != nil {
		return err
	}
	switch {
	case unit == 'W' && frac < 0:
		if err := p.add(n, week); err != nil {
			return err
		}
		return p.end()
	case unit == 'D' && frac < 0:
		if err := p.add(n, day); err != nil {
			return err
		}
		if p.i == len(p.s) {
			return nil
		}
		if p.s[p.i] != 'T' {
			return errDuration
		}
		p.i++
		return p.timePart()
	}
	return errDuration
}

// timePart parses H, M and S in that order, at least one of them.
func (p *durParser) timePart() error {
	order := map[byte]int{'H': 0, 'M': 1, 'S': 2}
	scale := map[byte]int64{'H': hour, 'M': minute, 'S': second}
	last := -1
	for p.i < len(p.s) {
		n, frac, unit, err := p.component()
		if err != nil {
			return err
		}
		pos, ok := order[unit]
		if !ok || pos <= last || (frac >= 0 && unit != 'S') {
			return errDuration
		}
		last = pos
		if err := p.add(n, scale[unit]); err != nil {
			return err
		}
		if frac > 0 {
			if err := p.add(frac, 1); err != nil {
				return err
			}
		}
	}
	if last < 0 {
		return errDuration
	}
	return nil
}

// component reads digits, an optional fraction and a unit letter. frac is
// -1 when there is no fraction, else the fraction in microseconds.
func (p *durParser) component() (n, frac int64, unit byte, err error) {
	frac = -1
	start := p.i
	for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
		if n > maxMicros/10 {
			return 0, 0, 0, errDuration
		}
		n = n*10 + int64(p.s[p.i]-'0')
		p.i++
	}
	if p.i == start || p.i == len(p.s) {
		return 0, 0, 0, errDuration
	}
	if p.s[p.i] == '.' {
		p.i++
		digits := 0
		frac = 0
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			if digits == 6 {
				return 0, 0, 0, errDuration
			}
			frac = frac*10 + int64(p.s[p.i]-'0')
			digits++
			p.i++
		}
		if digits == 0 || p.i == len(p.s) {
			return 0, 0, 0, errDuration
		}
		for ; digits < 6; digits++ {
			frac *= 10
		}
	}
	unit = p.s[p.i]
	p.i++
	return n, frac, unit, nil
}

func (p *durParser) add(n, scale int64) error {
	if n != 0 && n > (maxMicros-p.total)/scale {
		return errors.New("duration exceeds 2^53 - 1 microseconds")
	}
	p.total += n * scale
	return nil
}

func (p *durParser) end() error {
	if p.i != len(p.s) {
		return errDuration
	}
	return nil
}
