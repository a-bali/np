package tui

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"np/internal/catalog"
	"np/internal/nixops"
	"np/internal/search"
)

type Actions interface {
	System(context.Context) (string, error)
	Shell(context.Context, catalog.Version, string) (*exec.Cmd, error)
	Browser(context.Context, string) (*exec.Cmd, error)
}
type sizeLookup interface {
	Lookup(context.Context, catalog.Version, string, bool) nixops.OutputInfo
	Index(context.Context, string, string) nixops.BuildIndex
}
type Options struct {
	Query                                       string
	SearchOptions, AllSystems, Refresh, Offline bool
}
type sourceState struct {
	pending bool
	err     error
}
type row struct {
	text, href string
	version    *catalog.Version
	heading    bool
	muted      bool
	blocked    bool
	skipSize   bool
}
type Model struct {
	ctx                                  context.Context
	loader                               *catalog.Loader
	actions                              Actions
	sizes                                sizeLookup
	options                              Options
	input                                textinput.Model
	optionMode, allSystems, details      bool
	packageStarted, optionsStarted       bool
	width, height                        int
	system, notice                       string
	snapshots                            map[catalog.Source]*catalog.Snapshot
	states                               map[catalog.Source]sourceState
	index                                *search.Index
	indexSeq, searchSeq                  int
	searchCancel                         context.CancelFunc
	pendingSelection                     string
	searching, building                  bool
	searchErr                            error
	matches                              []int
	result, resultTop, detail, detailTop int
	rows                                 []row
	shownSizes                           map[string]nixops.OutputInfo
	inflight                             map[string]bool
	focusedTimeouts                      map[string]bool
	sizeCancel                           context.CancelFunc
	sizeContext                          context.Context
	sizeSeq                              int
	wantsSize                            string
	preview                              map[string]nixops.Size
	buildSystems                         map[string][]string
	indexLoaded                          bool
	builds                               map[[2]string][]catalog.Version
	supplementStarted                    bool
	supplementSlots                      chan struct{}
	evalSlots                            chan struct{}
	focusedKey                           string
	focusedCancel                        context.CancelFunc
}

type cachedSource struct {
	source   catalog.Source
	snapshot *catalog.Snapshot
	force    bool
}
type indexMsg struct {
	seq   int
	index *search.Index
}
type resultsMsg struct {
	seq     int
	matches []int
	err     error
}
type systemMsg struct {
	system string
	err    error
}
type actionMsg struct {
	text string
	err  error
}
type sizeMsg struct {
	seq     int
	key     string
	info    nixops.OutputInfo
	focused bool
	ctx     context.Context
}
type sizeTick struct{ seq int }
type previewMsg struct {
	seq   int
	index nixops.BuildIndex
}
type buildsMsg struct {
	seq  int
	key  [2]string
	rows []catalog.Version
}

func New(ctx context.Context, loader *catalog.Loader, actions Actions, sizes sizeLookup, options Options) *Model {
	input := textinput.New()
	input.Prompt = ""
	input.Placeholder = "Search names and descriptions…"
	input.CharLimit = 1024
	input.SetValue(options.Query)
	input.CursorEnd()
	input.Focus()
	m := &Model{ctx: ctx, loader: loader, actions: actions, sizes: sizes, options: options, input: input, optionMode: options.SearchOptions, allSystems: options.AllSystems, snapshots: map[catalog.Source]*catalog.Snapshot{}, states: map[catalog.Source]sourceState{}, shownSizes: map[string]nixops.OutputInfo{}, inflight: map[string]bool{}, focusedTimeouts: map[string]bool{}, builds: map[[2]string][]catalog.Version{}, supplementSlots: make(chan struct{}, 2), evalSlots: make(chan struct{}, 2)}
	m.detail = -1
	for _, s := range m.sources() {
		m.states[s] = sourceState{pending: true}
	}
	m.optionsStarted, m.packageStarted = m.optionMode, !m.optionMode
	return m
}
func (m *Model) sources() []catalog.Source {
	if m.optionMode {
		return catalog.OptionSources
	}
	return catalog.PackageSources
}
func (m *Model) Init() tea.Cmd {
	return tea.Batch(textinput.Blink, m.loadSources(m.sources(), m.options.Refresh, true), func() tea.Msg { s, e := m.actions.System(m.ctx); return systemMsg{s, e} })
}
func (m *Model) loadSources(sources []catalog.Source, force, readCache bool) tea.Cmd {
	if m.loader == nil {
		return nil
	}
	cmds := make([]tea.Cmd, 0, len(sources))
	for _, source := range sources {
		m.states[source] = sourceState{pending: true}
		cached := m.snapshots[source]
		if readCache {
			cmds = append(cmds, func() tea.Msg { return cachedSource{source, m.loader.Cached(source), force} })
		} else {
			cmds = append(cmds, m.loadSource(source, cached, force))
		}
	}
	return tea.Batch(cmds...)
}
func (m *Model) loadSource(source catalog.Source, cached *catalog.Snapshot, force bool) tea.Cmd {
	return func() tea.Msg { return m.loader.Load(m.ctx, source, cached, force, m.options.Offline) }
}
func (m *Model) buildIndex() tea.Cmd {
	m.indexSeq++
	seq := m.indexSeq
	m.building = true
	snapshots := make(map[catalog.Source]*catalog.Snapshot, len(m.snapshots))
	for s, v := range m.snapshots {
		snapshots[s] = v
	}
	options, system, all := m.optionMode, m.system, m.allSystems
	return func() tea.Msg {
		var entries []catalog.Package
		if options {
			byName := map[string]int{}
			for _, s := range catalog.OptionSources {
				if snap := snapshots[s]; snap != nil {
					for _, o := range snap.Options {
						i, found := byName[o.Name]
						if !found {
							i = len(entries)
							byName[o.Name] = i
							entries = append(entries, catalog.Package{Attr: o.Name})
						}
						entries[i].Options = append(entries[i].Options, o)
					}
				}
			}
		} else if all || system != "" {
			entries = catalog.Merge(snapshots, system, all)
		}
		return indexMsg{seq, search.New(entries)}
	}
}
func (m *Model) startSearch(selected string) tea.Cmd {
	if m.searchCancel != nil {
		m.searchCancel()
	}
	m.searchSeq++
	m.pendingSelection = selected
	seq := m.searchSeq
	m.searching = m.index != nil
	m.searchErr = nil
	if m.index == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.searchCancel = cancel
	idx, query := m.index, m.input.Value()
	return func() tea.Msg {
		found, err := idx.Find(ctx, query)
		return resultWithSelection{resultsMsg{seq, found, err}, selected}
	}
}

type resultWithSelection struct {
	resultsMsg
	selected string
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch x := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = x.Width, x.Height
		m.input.Width = max(5, m.width-17)
		m.rebuildRows(true)
		m.adjust()
		return m, m.scheduleSizes()
	case cachedSource:
		var build tea.Cmd
		if x.snapshot != nil {
			m.snapshots[x.source] = x.snapshot
			if m.optionMode == x.source.IsOptions() {
				build = m.buildIndex()
			}
		}
		return m, tea.Batch(build, m.loadSource(x.source, x.snapshot, x.force))
	case catalog.Loaded:
		m.states[x.Source] = sourceState{err: x.Err}
		old := m.snapshots[x.Source]
		if x.Snapshot != nil {
			m.snapshots[x.Source] = x.Snapshot
			if m.optionMode == x.Source.IsOptions() && old != x.Snapshot && (old == nil || x.Source.IsOptions() || old.Revision != x.Snapshot.Revision || old.Channel != x.Snapshot.Channel) {
				return m, m.buildIndex()
			}
		}
		return m, nil
	case indexMsg:
		if x.seq != m.indexSeq {
			return m, nil
		}
		m.building = false
		selected := m.selectedAttr()
		if selected == "" {
			selected = m.pendingSelection
		}
		m.index = x.index
		m.matches = nil
		return m, m.startSearch(selected)
	case resultWithSelection:
		if x.seq != m.searchSeq {
			return m, nil
		}
		m.searching = false
		m.pendingSelection = ""
		m.searchErr = x.err
		m.matches = x.matches
		oldAttr := x.selected
		if oldAttr == "" {
			m.resultTop = 0
		}
		m.result = 0
		if oldAttr != "" {
			for i, j := range m.matches {
				if m.index.Packages[j].Key() == oldAttr {
					m.result = i
					break
				}
			}
		}
		var focus tea.Cmd
		if len(m.matches) == 0 {
			m.details = false
			focus = m.input.Focus()
		}
		return m, tea.Batch(focus, m.selectionChanged(oldAttr == m.selectedAttr() && oldAttr != ""))
	case systemMsg:
		m.system = x.system
		if x.err != nil {
			m.notice = "Nix unavailable: " + compact(x.err)
		}
		if !m.optionMode && !m.allSystems {
			return m, m.buildIndex()
		}
		return m, m.selectionChanged(true)
	case sizeTick:
		if x.seq != m.sizeSeq {
			return m, nil
		}
		return m, tea.Batch(m.startSupplement(), m.startSizes())
	case previewMsg:
		if x.seq != m.sizeSeq {
			return m, nil
		}
		m.preview = x.index.Sizes
		m.buildSystems = x.index.Systems
		m.indexLoaded = true
		return m, m.selectionChanged(true)
	case buildsMsg:
		if x.seq != m.sizeSeq {
			return m, nil
		}
		if len(m.builds) >= 256 {
			for k := range m.builds {
				delete(m.builds, k)
				break
			}
		}
		m.builds[x.key] = x.rows
		return m, m.selectionChanged(true)
	case sizeMsg:
		if x.seq != m.sizeSeq || x.ctx.Err() != nil {
			return m, nil
		}
		delete(m.inflight, x.key)
		if x.focused && m.focusedCancel != nil {
			m.focusedCancel()
			m.focusedCancel = nil
		}
		if len(m.shownSizes) >= 4096 {
			for k := range m.shownSizes {
				delete(m.shownSizes, k)
				delete(m.focusedTimeouts, k)
				break
			}
		}
		m.shownSizes[x.key] = x.info
		if x.focused && x.info.Availability.TimedOut() {
			m.focusedTimeouts[x.key] = true
		}
		if m.allSystems && (x.info.Availability == nixops.InStore || x.info.Availability == nixops.PublicCache) {
			m.rebuildRows(true)
			m.adjust()
		}
		return m, m.startSizes()
	case actionMsg:
		m.notice = x.text
		if x.err != nil {
			m.notice += ": " + compact(x.err)
		}
		return m, nil
	case tea.KeyMsg:
		switch x.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "f5":
			if m.options.Offline {
				m.notice = "Offline mode: refresh disabled"
				return m, nil
			}
			for _, source := range m.sources() {
				if m.states[source].pending {
					return m, nil
				}
			}
			m.notice = ""
			clear(m.shownSizes)
			clear(m.focusedTimeouts)
			for k := range m.builds {
				if k[0] == m.selectedAttr() {
					delete(m.builds, k)
				}
			}
			m.resetSupplement("")
			return m, tea.Batch(m.loadSources(m.sources(), true, false), m.selectionChanged(true))
		case "ctrl+o":
			m.optionMode = !m.optionMode
			loaded := m.packageStarted
			if m.optionMode {
				loaded = m.optionsStarted
				m.optionsStarted = true
			} else {
				m.packageStarted = true
			}
			var load tea.Cmd
			if !loaded {
				load = m.loadSources(m.sources(), m.options.Refresh, true)
			}
			return m, tea.Batch(load, m.resetResults(), m.buildIndex())
		case "ctrl+a":
			if m.optionMode {
				return m, nil
			}
			m.allSystems = !m.allSystems
			return m, tea.Batch(m.resetResults(), m.buildIndex())
		case "esc":
			if m.details {
				m.details = false
				return m, tea.Batch(m.input.Focus(), m.startSizes())
			}
			return m, nil
		case "enter":
			if m.searching || len(m.matches) == 0 {
				return m, nil
			}
			if !m.details {
				m.details = true
				m.input.Blur()
				if !m.optionMode && m.detail < 0 {
					m.detail = m.nextAction(-1, 1)
				}
				m.adjust()
				return m, m.scheduleSizes()
			}
			return m, m.activate()
		case "up", "down", "pgup", "pgdown", "home", "end":
			return m, m.navigate(x.String())
		}
		if m.details {
			return m, nil
		}
	}
	if m.details {
		return m, nil
	}
	before := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if before != m.input.Value() {
		return m, tea.Batch(cmd, m.startSearch(""))
	}
	return m, cmd
}
func (m *Model) selected() *catalog.Package {
	if m.index == nil || m.result < 0 || m.result >= len(m.matches) {
		return nil
	}
	return &m.index.Packages[m.matches[m.result]]
}
func (m *Model) selectedAttr() string {
	if p := m.selected(); p != nil {
		return p.Key()
	}
	return ""
}
func (m *Model) resetResults() tea.Cmd {
	m.details, m.index, m.matches, m.rows = false, nil, nil, nil
	m.result, m.resultTop, m.detail, m.detailTop = 0, 0, -1, 0
	m.notice = ""
	return tea.Batch(m.startSearch(""), m.input.Focus(), m.scheduleSizes())
}
func (m *Model) selectionChanged(preserve bool) tea.Cmd {
	cmd := m.scheduleSizes()
	m.rebuildRows(preserve)
	m.adjust()
	return cmd
}

func (r row) actionKey() string {
	if r.blocked {
		return ""
	}
	if r.version != nil {
		return r.version.Key()
	}
	return r.href
}

func (m *Model) rebuildRows(preserve bool) {
	key := ""
	if preserve && m.detail >= 0 && m.detail < len(m.rows) {
		key = m.rows[m.detail].actionKey()
	}
	m.detail = -1
	if !preserve {
		m.detailTop = 0
	}
	m.rows = m.detailRows()
	if key != "" {
		for i, r := range m.rows {
			if r.actionKey() == key {
				m.detail = i
				return
			}
		}
		// Don't silently select a different action when a refresh removes one.
	}
}

func (m *Model) nextAction(from, step int) int {
	for i := from + step; i >= 0 && i < len(m.rows); i += step {
		if m.rows[i].actionKey() != "" {
			return i
		}
	}
	return -1
}

func (m *Model) navigateActions(key string) {
	current := m.detail
	next := -1
	switch key {
	case "home":
		next = m.nextAction(-1, 1)
	case "end":
		next = m.nextAction(len(m.rows), -1)
	case "up", "down":
		if key == "up" {
			if current < 0 {
				current = m.detailTop
			}
			next = m.nextAction(current, -1)
		} else {
			if current < 0 {
				current = m.detailTop - 1
			}
			next = m.nextAction(current, 1)
		}
	case "pgup", "pgdown":
		// Page through the prose as well as action rows. Only select an
		// action if it is visible on the new page.
		_, height := m.panes()
		m.detailTop = move(key, m.detailTop, max(0, len(m.rows)-height)+1, height)
		m.detail = -1
		if i := m.nextAction(m.detailTop-1, 1); i >= 0 && i < m.detailTop+height {
			m.detail = i
		}
		return
	}
	if next >= 0 {
		m.detail = next
	}
}

func move(key string, position, count, page int) int {
	switch key {
	case "up":
		position--
	case "down":
		position++
	case "pgup":
		position -= page
	case "pgdown":
		position += page
	case "home":
		position = 0
	case "end":
		position = count - 1
	}
	return max(0, min(position, count-1))
}
func (m *Model) navigate(key string) tea.Cmd {
	if m.searching {
		return nil
	}
	top, bottom := m.panes()
	if m.details {
		if m.optionMode {
			m.detailTop = move(key, m.detailTop, max(0, len(m.rows)-bottom)+1, bottom)
		} else {
			m.navigateActions(key)
		}
		m.adjust()
		return m.startSizes()
	}
	old := m.result
	m.result = move(key, m.result, len(m.matches), max(1, top-1))
	if m.result == old {
		return nil
	}
	return m.selectionChanged(false)
}
func window(pos, offset, count, height int) int {
	height = max(1, height)
	offset = min(offset, max(0, count-height))
	if pos < offset {
		return pos
	}
	if pos >= offset+height {
		return pos - height + 1
	}
	return offset
}
func (m *Model) adjust() {
	top, bottom := m.panes()
	m.resultTop = window(m.result, m.resultTop, len(m.matches), top)
	if m.detail >= len(m.rows) {
		m.detail = -1
	}
	if m.detail >= 0 {
		m.detailTop = window(m.detail, m.detailTop, len(m.rows), bottom)
		if bottom > 1 && m.detail+1 < len(m.rows) && m.detail+1 == m.detailTop+bottom && m.rows[m.detail+1].muted && m.rows[m.detail].version != nil {
			m.detailTop++
		}
	} else {
		m.detailTop = min(m.detailTop, max(0, len(m.rows)-bottom))
	}
}
func (m *Model) activate() tea.Cmd {
	if m.optionMode || m.detail < 0 || m.detail >= len(m.rows) {
		return nil
	}
	r := m.rows[m.detail]
	if r.actionKey() == "" {
		return nil
	}
	m.notice = ""
	if r.version != nil {
		if m.system == "" {
			m.notice = "Nix system not available"
			return nil
		}
		cmd, err := m.actions.Shell(m.ctx, *r.version, m.system)
		if err != nil {
			m.notice = "Shell: " + compact(err)
			return nil
		}
		return tea.ExecProcess(cmd, func(err error) tea.Msg { return actionMsg{"Shell exited", err} })
	}
	if r.href != "" {
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
			defer cancel()
			cmd, err := m.actions.Browser(ctx, r.href)
			if err == nil {
				b, runErr := cmd.CombinedOutput()
				err = runErr
				if err != nil && len(b) > 0 {
					err = fmt.Errorf("%w: %s", err, b)
				}
			}
			message := "Opened link"
			if err != nil {
				message = "Could not open link"
			}
			return actionMsg{message, err}
		}
	}
	return nil
}
func (m *Model) scheduleSizes() tea.Cmd {
	attr := ""
	if !m.optionMode {
		attr = m.selectedAttr()
	}
	if attr != m.wantsSize {
		m.resetSupplement(attr)
	}
	if attr == "" || m.system == "" {
		return nil
	}
	seq := m.sizeSeq
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return sizeTick{seq} })
}
func (m *Model) resetSupplement(attr string) {
	if m.sizeCancel != nil {
		m.sizeCancel()
	}
	m.sizeCancel = nil
	m.focusedCancel = nil
	m.focusedKey = ""
	m.wantsSize = attr
	m.sizeSeq++
	m.inflight = map[string]bool{}
	m.preview = nil
	m.buildSystems = nil
	m.indexLoaded = false
	m.supplementStarted = false
}
func (m *Model) startSupplement() tea.Cmd {
	p := m.selected()
	if p == nil || len(p.Options) > 0 || m.system == "" || m.options.Offline || m.supplementStarted {
		return nil
	}
	m.supplementStarted = true
	if m.sizeCancel == nil {
		m.beginSizes()
	}
	ctx, seq, attr, system := m.sizeContext, m.sizeSeq, p.Attr, m.system
	var cmds []tea.Cmd
	if m.sizes != nil {
		cmds = append(cmds, func() tea.Msg {
			select {
			case m.supplementSlots <- struct{}{}:
				defer func() { <-m.supplementSlots }()
			case <-ctx.Done():
				return nil
			}
			return previewMsg{seq, m.sizes.Index(ctx, attr, system)}
		})
	}
	if m.loader != nil && p.Preferred() != nil {
		// A matching version string does not identify a build or revision.
		for _, sys := range m.hydraSystems() {
			key := [2]string{attr, sys}
			if len(m.builds[key]) != 0 {
				continue
			}
			cmds = append(cmds, func() tea.Msg {
				select {
				case m.supplementSlots <- struct{}{}:
					defer func() { <-m.supplementSlots }()
				case <-ctx.Done():
					return nil
				}
				return buildsMsg{seq, key, m.loader.RecentBuilds(ctx, attr, sys)}
			})
		}
	}
	return tea.Batch(cmds...)
}

func (m *Model) hydraSystems() []string {
	systems := []string{m.system}
	if m.allSystems {
		for _, system := range nixops.IndexedSystems() {
			if system != m.system {
				systems = append(systems, system)
			}
		}
	}
	return systems
}
func (m *Model) startSizes() tea.Cmd {
	if m.optionMode || m.selectedAttr() == "" || m.system == "" || m.sizes == nil {
		return nil
	}
	if m.sizeCancel == nil {
		m.beginSizes()
	}
	_, height := m.panes()
	slots := cap(m.evalSlots)
	for key := range m.inflight {
		if key != m.focusedKey || m.focusedCancel == nil {
			slots--
		}
	}
	var cmds []tea.Cmd
	visible := m.rows[m.detailTop:min(len(m.rows), m.detailTop+height)]
	focusedKey := ""
	if m.details && m.detail >= 0 && m.detail < len(m.rows) && m.rows[m.detail].version != nil {
		focusedKey = m.rows[m.detail].version.OutputKey()
		visible = append([]row{m.rows[m.detail]}, visible...)
	}
	if m.focusedKey != focusedKey {
		if m.focusedCancel != nil {
			m.focusedCancel()
			delete(m.inflight, m.focusedKey)
			m.focusedCancel = nil
		}
		m.focusedKey = focusedKey
	}
	for _, r := range visible {
		if r.version == nil || r.skipSize {
			continue
		}
		v := *r.version
		key := v.OutputKey()
		focused := key == focusedKey
		if !focused && (slots <= 0 || (v.Source == catalog.History && v.StorePath == "" && !m.options.Offline)) {
			continue
		}
		if m.inflight[key] {
			continue
		}
		if info, ok := m.shownSizes[key]; ok && !(focused && info.Availability.TimedOut() && !m.focusedTimeouts[key]) {
			continue
		}
		m.inflight[key] = true
		seq, ctx, system := m.sizeSeq, m.sizeContext, m.system
		if focused {
			ctx, m.focusedCancel = context.WithCancel(ctx)
		} else {
			slots--
		}
		cmds = append(cmds, func() tea.Msg {
			if !focused {
				select {
				case m.evalSlots <- struct{}{}:
					defer func() { <-m.evalSlots }()
				case <-ctx.Done():
					return nil
				}
			}
			return sizeMsg{seq, key, m.sizes.Lookup(ctx, v, system, focused), focused, ctx}
		})
	}
	return tea.Batch(cmds...)
}
func (m *Model) beginSizes()   { m.sizeContext, m.sizeCancel = context.WithCancel(m.ctx) }
func compact(err error) string { return strings.Join(strings.Fields(err.Error()), " ") }
