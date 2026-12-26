// Package pins inspects declared contract pins and reconciles explicit snapshots offline.
package pins

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
)

const maxArtifactBytes = 32 << 20

type Manifest struct {
	Name                 string            `json:"name"`
	Version              string            `json:"version"`
	Scripts              map[string]string `json:"scripts"`
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
	Workspaces           json.RawMessage   `json:"workspaces"`
}

func ReadManifest(view *repoview.View, rel string) (*Manifest, error) {
	var cached Manifest
	if view.CachedParse(rel, "npm-manifest", &cached) {
		return &cached, nil
	}
	raw, err := view.Read(rel, repopath.MaxPolicyBytes)
	if err != nil {
		return nil, err
	}
	var manifest *Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, err
	}
	if manifest == nil {
		return nil, errors.New("expected a package manifest object")
	}
	view.CacheParse(rel, "npm-manifest", *manifest)
	return manifest, nil
}

type Result struct {
	Version     string        `json:"pins_version"`
	Snapshots   []Snapshot    `json:"snapshots"`
	Pins        []Observation `json:"pins"`
	Diagnostics []string      `json:"diagnostics"`
}

type Snapshot struct {
	Repo string `json:"repo"`
	repoview.Identity
}

type Observation struct {
	config.CrossRepoPin
	Snapshot         int    `json:"snapshot"`
	Declared         string `json:"declared_version,omitempty"`
	Observed         string `json:"observed_version,omitempty"`
	ArtifactIdentity string `json:"artifact_identity,omitempty"`
	representation   string
	Integrity        string `json:"integrity,omitempty"`
	ReleaseLine      string `json:"release_line,omitempty"`
	ProducerVersion  string `json:"producer_version,omitempty"`
	Status           string `json:"status"`
	Detail           string `json:"detail,omitempty"`
}

type Input struct {
	View       *repoview.View
	Pins       []config.CrossRepoPin
	Configured bool
}

func Reconcile(projects []Input) Result {
	out := Result{Version: "1", Snapshots: []Snapshot{}, Pins: []Observation{}, Diagnostics: []string{}}
	for i, p := range projects {
		out.Snapshots = append(out.Snapshots, Snapshot{p.View.Repo, p.View.Identity})
		if !p.Configured {
			out.Diagnostics = append(out.Diagnostics, fmt.Sprintf("%s has no Waypost policy", p.View.Repo))
			continue
		}
		for _, pin := range p.Pins {
			o := Inspect(p.View, pin)
			o.Snapshot = i
			out.Pins = append(out.Pins, o)
		}
	}
	type release struct{ contract, version, representation string }
	type signature struct {
		release
		algorithm string
	}
	newest := make(map[string]string)
	identities := make(map[signature]string)
	conflicts := make(map[release]bool)
	for _, pin := range out.Pins {
		if pin.Status != "aligned" || pin.ContractID == "" {
			continue
		}
		if pin.Role == "producer" && CompareVersion(pin.Observed, newest[pin.ContractID]) > 0 {
			newest[pin.ContractID] = pin.Observed
		}
		key := release{pin.ContractID, pin.Observed, pin.representation}
		if pin.representation == "" {
			continue
		}
		digests := []string{pin.ArtifactIdentity}
		if size, values := integrityParts(pin.Integrity); len(values) == 1 {
			kind := map[int]string{64: "sha512", 48: "sha384", 32: "sha256", 20: "sha1"}[size]
			digests = append(digests, fmt.Sprintf("%s:%x", kind, values[0]))
		}
		for _, digest := range digests {
			algorithm, value, ok := strings.Cut(digest, ":")
			if !ok {
				continue
			}
			sig := signature{key, algorithm}
			if seen := identities[sig]; seen != "" && seen != value {
				conflicts[key] = true
			}
			identities[sig] = value
		}
	}
	for i := range out.Pins {
		pin := &out.Pins[i]
		if pin.Status != "aligned" {
			continue
		}
		key := release{pin.ContractID, pin.Observed, pin.representation}
		switch {
		case conflicts[key]:
			pin.Status, pin.Detail = "drift", "same contract version has conflicting artifact bytes"
		case pin.Role == "consumer" && CompareVersion(newest[pin.ContractID], pin.Observed) > 0:
			pin.Status, pin.ProducerVersion = "behind", newest[pin.ContractID]
			pin.Detail = "consumer matches its declared release"
		}
	}
	return out
}

func Inspect(view *repoview.View, pin config.CrossRepoPin) Observation {
	o := Observation{CrossRepoPin: pin, Declared: pin.Version, Status: "unknown"}
	if pin.Source == nil {
		root, _ := ReadManifest(view, "package.json")
		contracts, _ := ReadManifest(view, "contracts/package.json")
		o.Observed = LegacyVersion(pin, root, contracts)
	} else {
		if err := inspectTyped(view, &o); err != nil {
			o.Status, o.Detail = "drift", err.Error()
			return o
		}
	}
	if o.Observed != "" {
		o.Status = "aligned"
		if o.Observed != pin.Version {
			o.Status, o.Detail = "drift", "declared and observed versions differ"
		}
		for i, r := range o.Observed {
			if r == '.' {
				o.ReleaseLine = o.Observed[:i] + ".x"
				break
			}
		}
	}
	return o
}

func inspectTyped(view *repoview.View, o *Observation) error {
	src := o.Source
	manifest, err := ReadManifest(view, src.Manifest)
	if err != nil {
		return fmt.Errorf("source manifest %q: %w", src.Manifest, err)
	}
	switch src.Kind {
	case "npm-package-version":
		o.Observed = DependencyVersion(manifest.Version)
		if o.Observed == "" {
			return errors.New("source manifest does not declare an exact package version")
		}
		if repopath.Valid(o.Artifact) && (strings.HasSuffix(o.Artifact, ".tgz") || strings.HasSuffix(o.Artifact, ".json") && !strings.HasPrefix(o.Artifact, "@") || view.Files[o.Artifact].Regular()) {
			return inspectArtifact(view, o, o.Artifact, manifest.Name, "")
		}
		return nil
	case "npm-dependency":
		spec, err := dependency(manifest, src.Package)
		if err != nil {
			return err
		}
		o.Observed = DependencyVersion(spec)
		if o.Observed == "" {
			return fmt.Errorf("dependency %q must declare an exact or vendored package version", src.Package)
		}
		integrity, err := lockIntegrity(view, src.Manifest, src.Package, o.Observed)
		if err != nil {
			return err
		}
		o.Integrity = integrity
		o.representation = "npm-tarball:" + src.Package
		if size, values := integrityParts(integrity); len(values) == 1 {
			kind := map[int]string{64: "sha512", 48: "sha384", 32: "sha256", 20: "sha1"}[size]
			o.ArtifactIdentity = fmt.Sprintf("%s:%x", kind, values[0])
		}
		if file, ok := strings.CutPrefix(spec, "file:"); ok {
			if strings.HasPrefix(file, "/") || strings.Contains(file, "\\") {
				return errors.New("vendored artifact must be within the repository")
			}
			rel := path.Join(path.Dir(src.Manifest), file)
			return inspectArtifact(view, o, rel, src.Package, integrity)
		}
		return nil
	}
	return fmt.Errorf("unsupported pin source %q", src.Kind)
}

func dependency(m *Manifest, name string) (string, error) {
	var value string
	for _, fields := range []map[string]string{m.Dependencies, m.DevDependencies, m.OptionalDependencies, m.PeerDependencies} {
		if other := fields[name]; other != "" {
			if value != "" && value != other {
				return "", fmt.Errorf("conflicting declarations for dependency %q", name)
			}
			value = other
		}
	}
	if value == "" {
		return "", fmt.Errorf("source manifest does not declare dependency %q", name)
	}
	return value, nil
}

func inspectArtifact(view *repoview.View, o *Observation, rel, name, integrity string) error {
	raw, err := view.Read(rel, maxArtifactBytes)
	if err != nil {
		return fmt.Errorf("artifact %q: %w", rel, err)
	}
	o.ArtifactIdentity = fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
	if strings.HasSuffix(rel, ".tgz") {
		o.representation = "npm-tarball:" + name
	} else {
		o.representation = "file:" + path.Base(rel)
	}
	if integrity != "" && !matchIntegrity(raw, integrity) {
		return fmt.Errorf("artifact %q fails lock integrity", rel)
	}
	if !strings.HasSuffix(rel, ".tgz") {
		return nil
	}
	zip, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("artifact %q: %w", rel, err)
	}
	defer zip.Close()
	tr := tar.NewReader(io.LimitReader(zip, maxArtifactBytes+1))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("artifact %q has no package manifest", rel)
		}
		if err != nil {
			return fmt.Errorf("artifact %q: %w", rel, err)
		}
		if h.Name != "package/package.json" {
			continue
		}
		if h.Size > repopath.MaxPolicyBytes || (h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA) {
			return fmt.Errorf("artifact %q manifest must be a bounded regular file", rel)
		}
		var m Manifest
		if err := json.NewDecoder(tr).Decode(&m); err != nil {
			return fmt.Errorf("artifact %q manifest: %w", rel, err)
		}
		if m.Version != o.Observed || (name != "" && m.Name != name) {
			return fmt.Errorf("artifact %q contains %s@%s, expected %s@%s", rel, m.Name, m.Version, name, o.Observed)
		}
		return nil
	}
}

// InputPaths discovers repository-local artifacts whose edits trigger the pin.
func InputPaths(view *repoview.View, pin config.CrossRepoPin) []string {
	src := pin.Source
	if src == nil {
		return nil
	}
	paths := []string{src.Manifest}
	if src.Kind != "npm-dependency" {
		return paths
	}
	dir := path.Dir(src.Manifest)
	for parent := dir; ; parent = path.Dir(parent) {
		lock := path.Join(parent, "package-lock.json")
		if _, exists := view.Files[lock]; exists {
			paths = append(paths, lock)
			break
		}
		if parent == "." {
			break
		}
	}
	if manifest, err := ReadManifest(view, src.Manifest); err == nil {
		if value, err := dependency(manifest, src.Package); err == nil {
			if file, ok := strings.CutPrefix(value, "file:"); ok && !strings.HasPrefix(file, "/") {
				if rel := path.Join(dir, file); repopath.Valid(rel) {
					paths = append(paths, rel)
				}
			}
		}
	}
	return paths
}
