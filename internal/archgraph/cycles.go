package archgraph

import "slices"

func detectObservedCycles(nodes []NodeMetrics, witnessFn func(u, v string) (ImportSite, bool)) []CycleWitness {
	adj := make(map[string][]string, len(nodes))
	for _, n := range nodes {
		adj[n.ID] = n.ObservedDependsOn
	}

	// Tarjan's algorithm. A node stays on the stack until its entire
	// strongly connected component has been identified.
	index := make(map[string]int, len(nodes))
	low := make(map[string]int, len(nodes))
	onStack := make(map[string]bool, len(nodes))
	stack := make([]string, 0, len(nodes))
	var cycles []CycleWitness
	var visit func(string)
	visit = func(u string) {
		index[u] = len(index) + 1
		low[u] = index[u]
		onStack[u] = true
		stack = append(stack, u)
		for _, v := range adj[u] {
			if index[v] == 0 {
				visit(v)
				low[u] = min(low[u], low[v])
			} else if onStack[v] {
				low[u] = min(low[u], index[v])
			}
		}
		if low[u] != index[u] {
			return
		}

		start := len(stack) - 1
		for stack[start] != u {
			start--
		}
		members := slices.Clone(stack[start:])
		stack = stack[:start]
		for _, member := range members {
			onStack[member] = false
		}
		if len(members) > 1 || slices.Contains(adj[u], u) {
			cycles = append(cycles, describeCycle(adj, members, witnessFn))
		}
	}

	for _, n := range nodes {
		if index[n.ID] == 0 {
			visit(n.ID)
		}
	}
	slices.SortFunc(cycles, func(a, b CycleWitness) int { return slices.Compare(a.Members, b.Members) })
	return cycles
}

func describeCycle(adj map[string][]string, members []string, witnessFn func(u, v string) (ImportSite, bool)) CycleWitness {
	slices.Sort(members)
	internal := make(map[string][]string, len(members))
	for _, u := range members {
		internal[u] = nil
	}
	cycle := CycleWitness{Members: members}
	for _, u := range members {
		for _, v := range adj[u] {
			if _, ok := internal[v]; ok {
				internal[u] = append(internal[u], v)
				cycle.Edges = append(cycle.Edges, CycleEdge{From: u, To: v})
			}
		}
	}
	sortCycleEdges(cycle.Edges)

	// Keep a real directed path for diagnostics. The first internal edge
	// has a return path because both endpoints are in the same SCC.
	first := cycle.Edges[0]
	parent := map[string]string{first.To: ""}
	queue := []string{first.To}
	for i := 0; i < len(queue) && queue[i] != first.From; i++ {
		u := queue[i]
		for _, v := range internal[u] {
			if _, seen := parent[v]; !seen {
				parent[v] = u
				queue = append(queue, v)
			}
		}
	}
	for u := first.From; u != first.To; u = parent[u] {
		cycle.Path = append(cycle.Path, u)
	}
	cycle.Path = append(cycle.Path, first.To)
	slices.Reverse(cycle.Path)
	cycle.Path = append([]string{first.From}, cycle.Path...)
	for i := 1; i < len(cycle.Path); i++ {
		if w, ok := witnessFn(cycle.Path[i-1], cycle.Path[i]); ok {
			cycle.Witnesses = append(cycle.Witnesses, w)
		}
	}
	return cycle
}
