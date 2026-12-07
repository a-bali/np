package catalog

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

type Source string

const (
	Stable      Source = "Stable"
	Unstable    Source = "Unstable"
	History     Source = "History"
	Latest      Source = "Latest"
	Hydra       Source = "Hydra"
	NixOSStable Source = "NixOS Stable"
	NixOS       Source = "NixOS" // Unstable; preserve the existing disk-cache identity.
	HomeManager Source = "Home Manager"
)

var PackageSources = []Source{Stable, Unstable, Latest, History}
var OptionSources = []Source{NixOSStable, NixOS, HomeManager}
var Sources = append(slices.Clone(PackageSources), OptionSources...)

func (s Source) IsOptions() bool { return s == NixOSStable || s == NixOS || s == HomeManager }

func (s Source) Label() string {
	if s == NixOS {
		return "NixOS Unstable"
	}
	return string(s)
}

type Option struct {
	Name                          string
	Source                        Source
	Description, Default, Example string
}

func (o Option) Key() string { return string(o.Source) + "\x00" + o.Name }

type OneOrMany[T any] []T

func (v *OneOrMany[T]) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*v = nil
		return nil
	}
	if len(b) > 0 && b[0] == '[' {
		return json.Unmarshal(b, (*[]T)(v))
	}
	var item T
	if err := json.Unmarshal(b, &item); err != nil {
		return err
	}
	*v = []T{item}
	return nil
}

type License struct {
	Name string `json:"fullName,omitempty"`
	SPDX string `json:"spdxId,omitempty"`
}

func (l *License) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &l.Name)
	}
	type plain License
	return json.Unmarshal(b, (*plain)(l))
}

type Meta struct {
	Description     string             `json:"description,omitempty"`
	LongDescription string             `json:"longDescription,omitempty"`
	Homepage        OneOrMany[string]  `json:"homepage,omitempty"`
	License         OneOrMany[License] `json:"license,omitempty"`
	Platforms       []string           `json:"platforms,omitempty"`
	BadPlatforms    []string           `json:"badPlatforms,omitempty"`
	Position        string             `json:"position,omitempty"`
	Changelog       string             `json:"changelog,omitempty"`
	MainProgram     string             `json:"mainProgram,omitempty"`
	Broken          bool               `json:"broken,omitempty"`
	Unfree          bool               `json:"unfree,omitempty"`
	Insecure        bool               `json:"insecure,omitempty"`
}
type Entry struct {
	Name    string `json:"name"`
	Pname   string `json:"pname,omitempty"`
	Version string `json:"version"`
	Meta    Meta   `json:"meta"`
}
type Revision struct {
	Commit  string `json:"rev"`
	Date    string `json:"date,omitempty"`
	NarHash string `json:"narHash,omitempty"`
}

func (r Revision) Day() string { d, _, _ := strings.Cut(r.Date, "T"); return d }

type Snapshot struct {
	Source    Source                    `json:"source"`
	Channel   string                    `json:"channel,omitempty"`
	Revision  Revision                  `json:"revision"`
	Fetched   time.Time                 `json:"fetched"`
	Entries   map[string]Entry          `json:"entries,omitempty"`
	Revisions []Revision                `json:"revisions,omitempty"`
	Versions  map[string]map[string]int `json:"versions,omitempty"`
	Options   []Option                  `json:"options,omitempty"`
}
type Version struct {
	Attr      string
	Value     string
	Source    Source
	Revision  Revision
	StorePath string // Exact output reported by Hydra; not a substitute for version validation.
	System    string // System of the Hydra output, when present.
}

func (v Version) Key() string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s", v.Source, v.Attr, v.Value, v.Revision.Commit)
}

// OutputKey changes when an exact build record is attached to a pin.
// Key stays stable so selection is preserved when the record arrives.
func (v Version) OutputKey() string {
	if v.StorePath == "" {
		return v.Key()
	}
	return v.Key() + "\x00" + v.System + "\x00" + v.StorePath
}

type Current struct {
	Entry
	Source   Source
	Revision Revision
}

type PlatformSupport uint8

const (
	PlatformUnknown PlatformSupport = iota
	PlatformSupported
	PlatformIncompatible
)

// Support describes platform metadata, not build or binary availability.
func (m Meta) Support(system string) PlatformSupport {
	switch {
	case system == "":
		return PlatformUnknown
	case slices.Contains(m.BadPlatforms, system):
		return PlatformIncompatible
	case len(m.Platforms) == 0:
		return PlatformUnknown
	case slices.Contains(m.Platforms, system):
		return PlatformSupported
	default:
		return PlatformIncompatible
	}
}

type Package struct {
	Attr                     string
	Stable, Unstable, Latest *Current
	Options                  []Option
	history                  map[string]int
	revisions                []Revision
}

func (p Package) Key() string {
	return p.Attr
}
func (p Package) Preferred() *Current {
	if p.Unstable != nil {
		return p.Unstable
	}
	if p.Stable != nil {
		return p.Stable
	}
	return p.Latest
}

// LatestVersion is the newest observed snapshot, not a lexical or semver maximum.
func (p Package) LatestVersion() string {
	var latest *Current
	for _, c := range []*Current{p.Latest, p.Unstable} {
		if c != nil && (latest == nil || c.Revision.Date > latest.Revision.Date) {
			latest = c
		}
	}
	if latest != nil {
		return latest.Version
	}
	if p.Stable != nil {
		return p.Stable.Version
	}
	return ""
}
func (p Package) Versions() []Version {
	out := make([]Version, 0, 3+len(p.history))
	seen := map[[2]string]bool{}
	for _, c := range []*Current{p.Stable, p.Unstable, p.Latest} {
		if c == nil || c.Version == "" {
			continue
		}
		key := [2]string{c.Version, c.Revision.Commit}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Version{Attr: p.Attr, Value: c.Version, Source: c.Source, Revision: c.Revision})
	}
	for v, i := range p.history {
		r := p.revisions[i]
		if !seen[[2]string{v, r.Commit}] {
			out = append(out, Version{Attr: p.Attr, Value: v, Source: History, Revision: r})
		}
	}
	SortVersions(out)
	return out
}
func SortVersions(out []Version) {
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Revision.Date != b.Revision.Date {
			return a.Revision.Date > b.Revision.Date
		}
		return a.Value < b.Value
	})
}
func Merge(snapshots map[Source]*Snapshot, system string, all bool) []Package {
	byAttr := make(map[string]*Package)
	dates := map[string]string{}
	h := snapshots[History]
	if h != nil {
		for _, r := range h.Revisions {
			dates[r.Commit] = r.Date
		}
	}
	for _, source := range []Source{Stable, Unstable, Latest} {
		s := snapshots[source]
		if s == nil {
			continue
		}
		rev := s.Revision
		if d := dates[rev.Commit]; d != "" {
			rev.Date = d
		}
		for attr, entry := range s.Entries {
			if entry.Version == "" || (!all && entry.Meta.Support(system) == PlatformIncompatible) {
				continue
			}
			p := byAttr[attr]
			if p == nil {
				p = &Package{Attr: attr}
				byAttr[attr] = p
			}
			c := &Current{entry, source, rev}
			switch source {
			case Stable:
				p.Stable = c
			case Unstable:
				p.Unstable = c
			case Latest:
				p.Latest = c
			}
		}
	}
	out := make([]Package, 0, len(byAttr))
	for _, p := range byAttr {
		if h != nil {
			p.history, p.revisions = h.Versions[p.Attr], h.Revisions
		}
		out = append(out, *p)
	}
	return out
}
