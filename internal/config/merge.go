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
