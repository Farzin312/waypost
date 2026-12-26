package archgraph

// ImportSite pinpoints a concrete file:line import in the repository.
type ImportSite struct {
	File             string `json:"file"`
	Line             int    `json:"line"`
	Specifier        string `json:"specifier"`
	TargetFile       string `json:"target_file"`
	TargetPackageDir string `json:"-"`
}

// ComponentEdge summarizes all observed static code imports from component From to To.
type ComponentEdge struct {
	From        string       `json:"from"`
	To          string       `json:"to"`
	FileCount   int          `json:"file_count"`
	ImportCount int          `json:"import_count"`
	Declared    bool         `json:"declared"`
	SampleSites []ImportSite `json:"sample_sites,omitempty"`
}

// NodeMetrics gives an AI agent the architectural role and blast-radius metrics of a component.
type NodeMetrics struct {
	ID                 string   `json:"id"`
	Root               string   `json:"root"`
	Kind               string   `json:"kind,omitempty"`
	Language           string   `json:"language,omitempty"`
	FileCount          int      `json:"file_count"`
	UnparsedFiles      int      `json:"unparsed_files,omitempty"` // source files whose imports the graph cannot read
	FanIn              int      `json:"fan_in"`
	FanOut             int      `json:"fan_out"`
	Criticality        string   `json:"criticality"` // "hub" | "entrypoint" | "leaf" | "standard" | "isolated"
	ObservedDependsOn  []string `json:"observed_depends_on,omitempty"`
	ObservedDependedBy []string `json:"observed_depended_by,omitempty"`
	DeclaredDependsOn  []string `json:"declared_depends_on,omitempty"`
	UndeclaredImports  []string `json:"undeclared_imports,omitempty"`
}

// CycleEdge is a directed import between two members of a cyclic component group.
type CycleEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// CycleWitness records a cyclic component group and one concrete cycle through it.
type CycleWitness struct {
	Members   []string     `json:"members"`
	Edges     []CycleEdge  `json:"edges"`
	Path      []string     `json:"path"`
	Witnesses []ImportSite `json:"witnesses,omitempty"`
}

// Violation represents one concrete architectural boundary breach with exact file:line location.
type Violation struct {
	RuleID           string      `json:"rule_id"`
	Kind             string      `json:"kind"`     // "cycle" | "undeclared-dependency" | "disallowed-dependency" | "denied-dependency" | "private-import"
	Severity         string      `json:"severity"` // "error" | "warn"
	From             string      `json:"from"`
	To               string      `json:"to,omitempty"`
	File             string      `json:"file,omitempty"`
	Line             int         `json:"line,omitempty"`
	Specifier        string      `json:"specifier,omitempty"`
	TargetFile       string      `json:"target_file,omitempty"`
	TargetPackageDir string      `json:"-"`
	Message          string      `json:"message"`
	CyclePath        []string    `json:"cycle_path,omitempty"`
	CycleMembers     []string    `json:"cycle_members,omitempty"`
	CycleEdges       []CycleEdge `json:"cycle_edges,omitempty"`
}

// BlastRadius reports file-level and component-level reverse impact for a set of changed files.
type BlastRadius struct {
	ChangedFiles         []string `json:"changed_files,omitempty"`
	DirectImporters      []string `json:"direct_importers,omitempty"`
	TransitiveFiles      []string `json:"transitive_files,omitempty"`
	DirectComponents     []string `json:"direct_components,omitempty"`
	TransitiveDependents []string `json:"transitive_dependents,omitempty"`
}

// Report is the complete live code architecture & boundary analysis result.
type Report struct {
	FilesScanned          int             `json:"files_scanned"`
	ImportsScanned        int             `json:"imports_scanned"`
	UnparsedFiles         int             `json:"unparsed_files,omitempty"` // source files in languages the graph cannot read
	UnparsedLanguages     []string        `json:"unparsed_languages,omitempty"`
	UnparsedComponents    []string        `json:"unparsed_components,omitempty"` // components with at least one unparsed source file
	BoundariesMode        string          `json:"boundaries_mode,omitempty"`     // "enforce" | "ratchet" | "warn" | "off"
	Nodes                 []NodeMetrics   `json:"nodes"`
	Edges                 []ComponentEdge `json:"edges,omitempty"`
	Cycles                []CycleWitness  `json:"cycles,omitempty"`
	Violations            []Violation     `json:"violations,omitempty"`
	GrandfatheredCount    int             `json:"grandfathered_count,omitempty"`
	ResolvedBaselineCount int             `json:"resolved_baseline_count,omitempty"`
	ScanErrors            []string        `json:"scan_errors,omitempty"`
	Hubs                  []string        `json:"hubs,omitempty"`
	Blast                 *BlastRadius    `json:"blast_radius,omitempty"`
	Advisories            []Advisory      `json:"advisories,omitempty"`

	// internal lookup maps for BlastRadius computation
	grandfathered []Violation
	rawImports    []RawImport
	fileOwner     map[string]string
	packages      map[string][]string // files of each Go package directory
	revCompAdj    map[string][]string
}
