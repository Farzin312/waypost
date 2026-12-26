package config

func mergeBoundaries(parent, child *BoundariesConfig) *BoundariesConfig {
	if child == nil {
		return parent
	}
	if parent == nil {
		parent = &BoundariesConfig{}
	}
	out := *parent
	if child.Enabled != nil {
		out.Enabled = child.Enabled
	}
	if child.Mode != "" {
		out.Mode = child.Mode
	}
	if child.Baseline != "" {
		out.Baseline = child.Baseline
	}
	if child.NoCycles != nil {
		out.NoCycles = child.NoCycles
	}
	if child.EnforceDeclaredDeps != nil {
		out.EnforceDeclaredDeps = child.EnforceDeclaredDeps
	}
	out.IgnorePaths = mergeUniqueStrings(parent.IgnorePaths, child.IgnorePaths)
	out.Rules = mergeByID(parent.Rules, child.Rules, func(r BoundaryRule) string { return r.ID })
	return &out
}

func mergeByID[T any](parent, child []T, idFn func(T) string) []T {
	out := make([]T, 0, len(parent)+len(child))
	idx := make(map[string]int, len(parent)+len(child))
	for _, item := range parent {
		id := idFn(item)
		idx[id] = len(out)
		out = append(out, item)
	}
	for _, item := range child {
		id := idFn(item)
		if pos, ok := idx[id]; ok {
			out[pos] = item
		} else {
			idx[id] = len(out)
			out = append(out, item)
		}
	}
	return out
}

func mergeUniqueStrings(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, s := range a {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range b {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func toSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, s := range items {
		m[s] = true
	}
	return m
}

func mergeConfigs(parent, child Config) Config {
	out := parent
	if child.SchemaVersion != "" {
		out.SchemaVersion = child.SchemaVersion
	}
	if child.Name != "" {
		out.Name = child.Name
	}
	if child.PresetVersion != "" {
		out.PresetVersion = child.PresetVersion
	}
	if child.Description != "" {
		out.Description = child.Description
	}
	out.Extends = child.Extends

	if child.Policy.FailClosedOnUnmapped != nil {
		out.Policy.FailClosedOnUnmapped = child.Policy.FailClosedOnUnmapped
	}
	if child.Policy.RequireFrozenLockInCI != nil {
		out.Policy.RequireFrozenLockInCI = child.Policy.RequireFrozenLockInCI
	}
	if child.Policy.EnforceBaseFloorInCI != nil {
		out.Policy.EnforceBaseFloorInCI = child.Policy.EnforceBaseFloorInCI
	}
	if child.Policy.MaxContextItems > 0 {
		out.Policy.MaxContextItems = child.Policy.MaxContextItems
	}
	out.Policy.TrustPaths = mergeUniqueStrings(parent.Policy.TrustPaths, child.Policy.TrustPaths)

	out.Boundaries = mergeBoundaries(parent.Boundaries, child.Boundaries)
	out.AgentsPolicy = mergeAgentsPolicy(parent.AgentsPolicy, child.AgentsPolicy)
	out.GuardPolicy = mergeGuardPolicy(parent.GuardPolicy, child.GuardPolicy)
	out.Agents = mergeByID(parent.Agents, child.Agents, func(a RepoAgent) string { return a.ID })

	out.Rules = mergeByID(parent.Rules, child.Rules, func(r Rule) string { return r.ID })
	out.Components = mergeByID(parent.Components, child.Components, func(c ComponentConfig) string { return c.ID })
	out.Pins = mergeByID(parent.Pins, child.Pins, func(p CrossRepoPin) string { return p.ID })
	out.Checks = mergeByID(parent.Checks, child.Checks, func(c Check) string { return c.ID })
	out.Skills = mergeByID(parent.Skills, child.Skills, func(s SkillRef) string { return s.ID })
	out.Providers = mergeByID(parent.Providers, child.Providers, func(p ProviderConfig) string { return p.ID })
	out.CoverageGaps = mergeUniqueStrings(parent.CoverageGaps, child.CoverageGaps)
	out.DisableChecks = mergeUniqueStrings(parent.DisableChecks, child.DisableChecks)
	out.DisableRules = mergeUniqueStrings(parent.DisableRules, child.DisableRules)
	out.Retirements = mergeRetirements(parent, child)
	out.DisableRetirements = mergeUniqueStrings(parent.DisableRetirements, child.DisableRetirements)

	if len(child.DisableRules) > 0 {
		disabled := toSet(child.DisableRules)
		filtered := out.Rules[:0]
		for _, r := range out.Rules {
			if !disabled[r.ID] {
				filtered = append(filtered, r)
			}
		}
		out.Rules = filtered
	}
	if len(child.DisableChecks) > 0 {
		disabled := toSet(child.DisableChecks)
		filtered := out.Checks[:0]
		for _, c := range out.Checks {
			if !disabled[c.ID] {
				filtered = append(filtered, c)
			}
		}
		out.Checks = filtered
	}

	return out
}
