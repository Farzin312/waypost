package staleness

import (
	"slices"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
)

// Select orders retirements for an agent about to change paths: first those
// that apply to one of the paths, then those about guidance, which hold
// everywhere. Without paths it returns all of them. The rest apply elsewhere.
func Select(retirements []config.Retirement, paths []string) []config.Retirement {
	if len(paths) == 0 {
		return retirements
	}
	var scoped, general []config.Retirement
	for _, r := range retirements {
		globs := compmap.CompileGlobs(append(slices.Clone(r.Match.Paths), r.Scopes...))
		switch {
		case slices.ContainsFunc(paths, func(rel string) bool { return compmap.MatchCompiled(globs, rel) }):
			scoped = append(scoped, r)
		case compmap.MatchAnyGlob(r.ScopeGlobs(), "AGENTS.md"):
			general = append(general, r)
		}
	}
	return append(scoped, general...)
}
