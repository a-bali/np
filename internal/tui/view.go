package tui

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"np/internal/catalog"
	"np/internal/nixops"
)

var (
	accent              = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#5636B1", Dark: "#BFA6FF"}).Bold(true)
	muted               = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#555875", Dark: "#999EB7"})
	selected            = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#26114F", Dark: "#FFFFFF"}).Background(lipgloss.AdaptiveColor{Light: "#E6DAFF", Dark: "#42336C"}).Bold(true)
	selectedDescription = selected.Foreground(lipgloss.AdaptiveColor{Light: "#5C4E78", Dark: "#D3C7ED"}).Bold(false)
	green               = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#08654B", Dark: "#70E0BC"})
	amber               = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#824500", Dark: "#FFD294"})
)

func (m *Model) panes() (int, int) {
	available := max(2, m.height-7)
	top := max(1, available*2/5)
	return top, available - top
}
func (m *Model) View() string {
	if m.width < 32 || m.height < 11 {
		return "np — enlarge terminal (32 × 11)"
	}
	w := m.width
	top, bottom := m.panes()
	mode := "PACKAGES"
	if m.optionMode {
		mode = "OPTIONS"
	}
	lines := []string{fit(accent.Render(" np ")+muted.Render(mode)+"  "+m.input.View(), w), fit(m.sourceLine(), w)}
	results := fmt.Sprintf("RESULTS  %d", len(m.matches))
	if len(m.matches) > 0 {
		results += fmt.Sprintf(" · %d/%d", m.result+1, len(m.matches))
	}
	if m.searching {
		results = "RESULTS · searching…"
	}
	lines = append(lines, m.header(results, !m.details))
	cols := "  Name + description"
	if !m.optionMode {
		cols = resultColumns(w, "  Name + description", "Stable", "Unstable", "Latest channel", false)
	}
	lines = append(lines, fit(accent.Render(cols), w))
	for i := m.resultTop; i < m.resultTop+top; i++ {
		line := ""
		if !m.searching && i < len(m.matches) {
			line = m.resultLine(i, w)
		} else if i == m.resultTop {
			switch {
			case m.searching || m.building || m.index == nil:
				line = muted.Render("  Loading catalog…")
			case m.searchErr != nil:
				line = amber.Render("  " + clean(compact(m.searchErr)))
			case !m.optionMode && !m.allSystems && m.system == "":
				line = muted.Render("  Waiting for Nix system (Ctrl+A: all architectures)")
			case len(m.matches) == 0:
				line = muted.Render("  No matches")
			}
		}
		lines = append(lines, fit(line, w))
	}
	p := m.selected()
	title := "DETAILS"
	if p != nil {
		title += " · " + clean(p.Attr)

	}
	lines = append(lines, m.header(title, m.details))
	for i := m.detailTop; i < m.detailTop+bottom; i++ {
		line := ""
		if p != nil && i < len(m.rows) {
			line = m.detailLine(i, w)
		}
		lines = append(lines, fit(line, w))
	}
	notice := m.notice
	if notice == "" && p != nil && m.details && m.detail >= 0 && m.detail < len(m.rows) {
		r := m.rows[m.detail]
		if r.version != nil && !r.blocked {
			notice = m.outputNotice(r.version.OutputKey()) + " · " + r.version.Revision.Commit + " · Enter: nix shell"
		} else if r.href != "" {
			notice = r.href
		}
	}
	if notice == "" {
		for _, s := range m.sources() {
			if state := m.states[s]; state.err != nil {
				notice = string(s) + ": " + compact(state.err)
				break
			}
		}
	}
	if notice == "" {
		if m.optionMode {
			notice = "Search combines fuzzy matching and Go regex."
		} else {
			notice = "≈ indexed build estimate · sizes are for the main output, not its closure."
		}
	}
	lines = append(lines, fit(muted.Render(" "+singleLine(notice)), w))
	help := " ↑↓ PgUp/PgDn Home/End · Enter details · ^O options/packages · ^A architectures · F5 refresh · ^C quit"
	if m.optionMode {
		help = " ↑↓ PgUp/PgDn Home/End · Enter details · ^O options/packages · F5 refresh · ^C quit"
	}
	if m.details {
		if m.optionMode {
			help = " ↑↓ PgUp/PgDn Home/End scroll · Esc search · ^O options/packages · ^C quit"
		} else {
			help = " ↑↓ actions · PgUp/PgDn scroll · Home/End first/last action · Enter open · Esc search · ^C quit"
		}
	}
	lines = append(lines, fit(muted.Render(help), w))
	return strings.Join(lines, "\n")
}
func (m *Model) header(s string, active bool) string {
	prefix := " ─ "
	if active {
		prefix = " ▸ "
	}
	s = fit(prefix+s+" ", m.width)
	s += strings.Repeat("─", max(0, m.width-lipgloss.Width(s)))
	if active {
		return accent.Render(s)
	}
	return muted.Render(s)
}
func (m *Model) sourceLine() string {
	var bits []string
	if !m.optionMode {
		system := m.system
		if system == "" {
			system = "detecting system…"
		}
		if m.allSystems {
			system = "all architectures"
		}
		bits = append(bits, accent.Render(system))
	}
	for _, s := range m.sources() {
		snap, state := m.snapshots[s], m.states[s]
		label := s.Label()
		if (s == catalog.Stable || s == catalog.NixOSStable) && snap != nil && snap.Channel != "" {
			label += " " + strings.TrimPrefix(snap.Channel, "nixos-")
		}
		switch {
		case state.pending:
			label += " …"
		case state.err != nil && snap == nil:
			label += " unavailable"
		case state.err != nil:
			label += " cached"
		case snap == nil:
			label += " unavailable"
		default:
			label += " ✓"
		}
		if state.err != nil {
			bits = append(bits, amber.Render(label))
		} else {
			bits = append(bits, muted.Render(label))
		}
	}
	if m.options.Offline {
		bits = append(bits, amber.Render("offline"))
	}
	return "  " + strings.Join(bits, "  ·  ")
}
func resultColumnWidths(w int) (left, col int) {
	col = min(19, max(8, w/7))
	return w - col*3 - 3, col
}

func resultColumns(w int, left, stable, unstable, latest string, color bool) string {
	space, col := resultColumnWidths(w)
	left = pad(left, space)
	values := pad(stable, col) + " " + pad(unstable, col) + " " + pad(latest, col)
	if color {
		values = green.Render(values)
	}
	return left + " " + values
}
func (m *Model) resultLine(i, w int) string {
	p := m.index.Packages[m.matches[i]]
	marker := "  "
	if i == m.result {
		marker = "› "
	}
	name, desc := marker+clean(p.Attr), ""
	if len(p.Options) > 0 {
		var sources []string
		for _, o := range p.Options {
			label := o.Source.Label()
			if o.Source == catalog.NixOSStable {
				label = "Stable"
			}
			if o.Source == catalog.NixOS {
				label = "Unstable"
			}
			sources = append(sources, label)
			if desc == "" {
				desc = singleLine(o.Description)
			}
		}
		badge := " [" + strings.Join(sources, ", ") + "]"
		if budget := w - lipgloss.Width(badge); budget >= 8 {
			name = fit(name, budget)
		}
		name += badge
	} else if c := p.Preferred(); c != nil {
		desc = singleLine(c.Meta.Description)
	}
	active := i == m.result && !m.details
	leftWidth, col := w, 0
	if len(p.Options) == 0 {
		leftWidth, col = resultColumnWidths(w)
	}
	name = fit(name, leftWidth)
	remaining := leftWidth - lipgloss.Width(name)
	var left string
	if active {
		// Style adjacent spans independently: an embedded description reset
		// would otherwise cancel the row background for the columns after it.
		left = selected.Render(name)
		if desc != "" && remaining > 2 {
			left += selectedDescription.Render(pad("  "+desc, remaining))
		} else {
			left += selected.Render(strings.Repeat(" ", remaining))
		}
	} else {
		left = name
		if desc != "" && remaining > 2 {
			left += muted.Render(fit("  "+desc, remaining))
		}
	}
	if len(p.Options) == 0 {
		value := func(c *catalog.Current) string {
			if c == nil {
				return "—"
			}
			return clean(c.Version)
		}
		if active {
			return left + selected.Render(" "+pad(value(p.Stable), col)+" "+pad(value(p.Unstable), col)+" "+pad(clean(p.LatestVersion()), col))
		}
		return resultColumns(w, left, value(p.Stable), value(p.Unstable), clean(p.LatestVersion()), true)
	}
	return left
}
func (m *Model) detailLine(i, w int) string {
	r := m.rows[i]
	marker := "  "
	if m.details && i == m.detail {
		marker = "› "
	}
	line := marker + r.text
	switch {
	case r.version != nil:
		v := r.version
		k := v.OutputKey()
		sz := m.shownSizes[k]
		preview := m.preview[v.Value]
		draw := func(exact, estimate *uint64) string {
			if exact != nil {
				return bytes(exact)
			}
			if estimate != nil {
				return "≈" + bytes(estimate)
			}
			if m.inflight[k] {
				return "…"
			}
			return "—"
		}
		date := v.Revision.Day()
		if date == "" {
			date = "—"
		}
		version := marker + clean(v.Value)
		if w >= 86 && v.Source != catalog.History {
			source := string(v.Source)
			if v.Source == catalog.Latest {
				source = "Unstable small"
			}
			version += " · " + source
		} else if w >= 86 {
			version += " · Indexed pin"
		}
		if w >= 120 && v.StorePath != "" && v.Source != catalog.Hydra {
			version += " · Hydra build"
		}
		if !r.blocked && w >= 100 {
			status := string(sz.Availability)
			if m.inflight[k] && sz.Availability.TimedOut() {
				status = "Retrying…"
			}
			if status == "" {
				status = "Not checked"
				if m.inflight[k] {
					status = "Checking…"
				}
			}
			version += " · " + status
		}
		download, installed := "—", "—"
		if !r.blocked {
			download, installed = draw(sz.Download, preview.Download), draw(sz.Installed, preview.Installed)
		}
		line = historyColumns(w, version, date, clean(v.Revision.Commit[:min(12, len(v.Revision.Commit))]), download, installed)
	case r.href != "":
		line = marker + "↗ " + r.text + "  " + clean(r.href)
	case r.heading && r.text == "history-columns":
		line = historyColumns(w, marker+"Version", "Revision date", "Hash", "Download", "Installed")
	}
	if r.muted || r.blocked {
		return muted.Render(fit(line, w))
	}
	if m.details && i == m.detail {
		return highlight(line, w)
	}
	if r.heading {
		return accent.Render(fit(line, w))
	}
	if r.href != "" {
		return green.Render(fit(line, w))
	}
	return fit(line, w)
}
func (m *Model) outputNotice(key string) string {
	info := m.shownSizes[key]
	if m.inflight[key] && info.Availability.TimedOut() {
		return "retrying availability lookup…"
	}
	switch info.Availability {
	case nixops.InStore:
		return "main output in local store"
	case nixops.PublicCache:
		return "main output listed on cache.nixos.org"
	case nixops.NotInPublicCache:
		return "not in local store or public cache; may build from source"
	case nixops.LookupTimeout, nixops.SourceTimeout, nixops.CacheTimeout, nixops.StoreTimeout:
		return string(info.Availability)
	case nixops.BrokenBlocked, nixops.UnfreeBlocked, nixops.SourceFailed, nixops.EvalFailed:
		if info.Detail != "" {
			return string(info.Availability) + ": " + info.Detail
		}
		return string(info.Availability)
	case nixops.CheckFailed:
		return "could not check output availability; may build from source"
	case nixops.Offline:
		return "offline; availability not checked"
	default:
		if m.inflight[key] {
			return "checking output availability…"
		}
		return "output not checked"
	}
}

func historyColumns(w int, version, date, hash, download, installed string) string {
	if w < 64 {
		if date == "Revision date" {
			date = "Rev. date"
		}
		return pad(version, max(3, w-30)) + " " + pad(date, 10) + " " + pad(hash, 6) + " " + pad(download, 5) + " " + pad(installed, 5)
	}
	size := min(14, max(9, w/8))
	return pad(version, w-29-2*size) + " " + pad(date, 13) + " " + pad(hash, 12) + " " + pad(download, size) + " " + pad(installed, size)
}
func pad(s string, w int) string {
	s = fit(s, w)
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}
func (m *Model) detailRows() []row {
	p := m.selected()
	if p == nil {
		return nil
	}
	var rows []row
	section := func(label, text, fallback string) {
		rows = append(rows, row{text: label, heading: true})
		if strings.TrimSpace(text) == "" {
			text = fallback
		}
		rows = append(rows, wrapRows(text, m.width-2)...)
	}
	if len(p.Options) > 0 {
		for i, o := range p.Options {
			if i > 0 {
				rows = append(rows, row{})
			}
			label := o.Source.Label()
			if s := m.snapshots[o.Source]; o.Source == catalog.NixOSStable && s != nil && s.Channel != "" {
				label += " · " + s.Channel
			}
			rows = append(rows, row{text: label, heading: true})
			section("Description", o.Description, "Not documented")
			section("Default", o.Default, "Not documented")
			section("Example", o.Example, "Not documented")
		}
		return rows
	}
	c := p.Preferred()
	if c != nil {
		desc := c.Meta.LongDescription
		if c.Meta.Description != "" && !strings.Contains(desc, c.Meta.Description) {
			desc = strings.TrimSpace(c.Meta.Description + "\n\n" + desc)
		}
		section("Description", desc, "Not documented")
	}
	rows = append(rows, row{text: "Links", heading: true})
	linkStart := len(rows)
	seen := map[string]bool{}
	link := func(name, href string) {
		u, err := url.Parse(href)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || seen[href] {
			return
		}
		rows = append(rows, row{text: name, href: href})
		seen[href] = true
	}
	for _, c := range []*catalog.Current{p.Unstable, p.Stable, p.Latest} {
		if c == nil {
			continue
		}
		label := string(c.Source)
		meta := c.Meta
		for _, h := range meta.Homepage {
			link("Upstream · "+label, h)
		}
		link("Changelog · "+label, meta.Changelog)
		if pos, ok := sourcePath(meta.Position); ok {
			link("Nixpkgs source · "+label, "https://github.com/NixOS/nixpkgs/blob/"+c.Revision.Commit+"/"+pos)
		}
	}
	if len(rows) == linkStart {
		rows = append(rows, row{text: "No links available"})
	}
	title := "History"
	if m.allSystems {
		title += " · all systems"
	} else if m.system != "" {
		title += " · " + m.system
	}
	rows = append(rows, row{text: title, heading: true}, row{text: "history-columns", heading: true})
	versions := p.Versions()
	pin := func(v catalog.Version) [2]string { return [2]string{v.Value, v.Revision.Commit} }
	confirmed := map[[2]string][]string{}
	for _, system := range m.hydraSystems() {
		for _, v := range m.builds[[2]string{p.Attr, system}] {
			k := pin(v)
			confirmed[k] = append(confirmed[k], system)
			found := false
			for i, base := range versions {
				if pin(base) == k {
					if system == m.system {
						// Attach a store path only for the host's build.
						versions[i].StorePath = v.StorePath
						versions[i].System = v.System
					}
					found = true
					break
				}
			}
			if !found {
				versions = append(versions, v)
			}
		}
	}
	catalog.SortVersions(versions)
	for _, v := range versions {
		systems, incompatible := m.versionSystems(p, v, confirmed[pin(v)])
		if incompatible && !m.allSystems {
			continue
		}
		rows = append(rows, row{version: &v, blocked: incompatible || m.system == "", skipSize: incompatible})
		if m.allSystems {
			label := "Builds: " + strings.Join(systems, ", ")
			if len(systems) == 0 {
				label = "Builds: not confirmed"
				if !m.indexLoaded && !m.options.Offline && m.system != "" && m.sizes != nil {
					label = "Builds: checking…"
				}
			}
			if incompatible {
				label += " · unavailable on " + clean(m.system)
			} else if m.system != "" && len(systems) > 0 && !slices.Contains(systems, m.system) {
				label += " · no indexed build on " + clean(m.system)
			}
			rows = append(rows, row{text: "  " + label, muted: true})
		}
	}
	return rows
}

// Indexed builds are version-level evidence, not a basis for blocking pins.
func (m *Model) versionSystems(p *catalog.Package, v catalog.Version, confirmed []string) (systems []string, incompatible bool) {
	systems = slices.Clone(m.buildSystems[v.Value])
	for _, system := range confirmed {
		if !slices.Contains(systems, system) {
			systems = append(systems, system)
		}
	}
	status := m.shownSizes[v.OutputKey()].Availability
	exactHost := m.system != "" && (v.System == m.system || status == nixops.InStore || status == nixops.PublicCache)
	if exactHost && !slices.Contains(systems, m.system) {
		systems = append(systems, m.system)
	}
	slices.Sort(systems)
	if v.System != "" && v.System != m.system {
		return systems, true
	}
	for _, c := range []*catalog.Current{p.Stable, p.Unstable, p.Latest} {
		if c != nil && c.Source == v.Source && c.Meta.Support(m.system) == catalog.PlatformIncompatible {
			return systems, true
		}
	}
	return systems, false
}
func sourcePath(position string) (string, bool) {
	if position == "" {
		return "", false
	}
	path, line, has := strings.Cut(position, ":")
	if !strings.HasPrefix(path, "pkgs/") {
		return "", false
	}
	u := url.URL{Path: path}
	if has {
		first, _, _ := strings.Cut(line, ":")
		if n, err := strconv.Atoi(first); err == nil && n > 0 {
			u.Fragment = fmt.Sprintf("L%d", n)
		}
	}
	return u.String(), true
}
func wrapRows(text string, width int) []row {
	width = max(20, width)
	var rows []row
	for _, raw := range strings.Split(strings.TrimSpace(text), "\n") {
		wrapped := ansi.Wrap(clean(strings.ReplaceAll(raw, "\t", "    ")), width, "- ")
		for _, line := range strings.Split(ansi.Hardwrap(wrapped, width, true), "\n") {
			rows = append(rows, row{text: line})
		}
	}
	return rows
}
func bytes(n *uint64) string {
	if n == nil {
		return "—"
	}
	if *n < 1024 {
		return fmt.Sprintf("%d B", *n)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	v := float64(*n) / 1024
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
func singleLine(s string) string       { return strings.Join(strings.Fields(clean(s)), " ") }
func fit(s string, w int) string       { return ansi.Truncate(s, max(0, w), "…") }
func highlight(s string, w int) string { return selected.Render(pad(s, w)) }
