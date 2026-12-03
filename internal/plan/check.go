package plan

import (
	"errors"
	"os"
	"sort"

	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// SeedCheck is what CheckSeeds found.
type SeedCheck struct {
	Roots    int      // distinct seed sources declared: directories, and files in the list form
	Files    int      // seed files below them
	Profiles []string // mutate profiles whose seeds were held to the per-plan limits
}

// CheckSeeds checks the seeds of every target the project declares, as
// doctor does; a plan checks only its profile's targets. Each seed directory
// is walked on its own, with the rules a plan applies, so one that a plan
// would refuse is refused here. The per-plan limits are then applied to each
// mutate profile Select accepts, summed over that profile's seed
// directories. Seeds of targets that are never planned together are never
// held to one plan's limits.
func CheckSeeds(p *project.Project, root *os.Root) (*SeedCheck, error) {
	type usage struct {
		entries int
		bytes   int64
	}
	used := map[string]usage{}
	sources := map[string]bool{}
	c := &SeedCheck{}
	for _, t := range p.Targets {
		if t.Seeds.None() {
			continue
		}
		if _, ok := used[t.Seeds.Key()]; ok {
			continue
		}
		d := &DirSeeds{Root: root}
		m, err := d.Of(t.Seeds)
		if err != nil {
			return nil, withPrefix(err, "target "+t.Name+": ")
		}
		used[t.Seeds.Key()] = usage{d.entries, d.bytes}
		if t.Seeds.Sources == nil {
			sources[t.Seeds.Dir] = true
		}
		for _, s := range t.Seeds.Sources {
			sources[s] = true
		}
		c.Roots = len(sources)
		c.Files += len(m.Entries)
	}

	names := make([]string, 0, len(p.Profiles))
	for n := range p.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if p.Profiles[n].Mode != "mutate" {
			continue
		}
		s, err := Select(p, n)
		if err != nil {
			continue // the profile check reports it
		}
		var total usage
		seen := map[string]bool{}
		for _, t := range s.targets {
			if t.Seeds.None() || seen[t.Seeds.Key()] {
				continue
			}
			seen[t.Seeds.Key()] = true
			total.entries += used[t.Seeds.Key()].entries
			total.bytes += used[t.Seeds.Key()].bytes
		}
		if total.entries > entryLimit {
			return nil, invalid("profile %s: more than %d seed files and directories, the limit per plan", n, entryLimit)
		}
		if total.bytes > byteLimit {
			return nil, invalid("profile %s: seeds exceed %d bytes, the limit per plan", n, byteLimit)
		}
		c.Profiles = append(c.Profiles, n)
	}
	return c, nil
}

// withPrefix puts prefix before a planner refusal's message, keeping its
// kind.
func withPrefix(err error, prefix string) error {
	var pe *Error
	if errors.As(err, &pe) {
		return &Error{pe.Kind, prefix + pe.Msg}
	}
	return err
}
