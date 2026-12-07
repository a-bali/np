package tui

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"np/internal/catalog"
	"np/internal/nixops"
	"np/internal/search"
)

type fakeActions struct {
	shell catalog.Version
	link  string
}

func (f *fakeActions) System(context.Context) (string, error) { return "aarch64-darwin", nil }
func (f *fakeActions) Shell(ctx context.Context, v catalog.Version, _ string) (*exec.Cmd, error) {
	f.shell = v
	return exec.CommandContext(ctx, "true"), nil
}
func (f *fakeActions) Browser(ctx context.Context, href string) (*exec.Cmd, error) {
	f.link = href
	return exec.CommandContext(ctx, "true"), nil
}

func TestKeyboardAndActionDispatch(t *testing.T) {
	rev := catalog.Revision{Commit: strings.Repeat("a", 40)}
	snapshot := &catalog.Snapshot{Revision: rev, Channel: "nixos-26.11", Entries: map[string]catalog.Entry{"hello": {Version: "2", Meta: catalog.Meta{Description: "A friendly greeting", Homepage: []string{"https://example.org/hello"}}}, "foo": {Version: "1"}}}
	actions := &fakeActions{}
	m := New(context.Background(), nil, actions, nil, Options{})
	m.system = "aarch64-darwin"
	m.snapshots[catalog.Stable] = snapshot
	m.index = search.New(catalog.Merge(m.snapshots, "", true))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 23})
	m.Update(m.startSearch("")())
	key := func(k tea.KeyType) tea.Cmd { t.Helper(); _, cmd := m.Update(tea.KeyMsg{Type: k}); return cmd }
	key(tea.KeyEnd)
	if m.selectedAttr() != "hello" {
		t.Fatal(m.selectedAttr())
	}
	key(tea.KeyHome)
	if m.selectedAttr() != "foo" {
		t.Fatal(m.selectedAttr())
	}
	key(tea.KeyPgDown)
	if m.selectedAttr() != "hello" {
		t.Fatal(m.selectedAttr())
	}
	key(tea.KeyPgUp)
	if m.selectedAttr() != "foo" {
		t.Fatal(m.selectedAttr())
	}
	key(tea.KeyDown)
	key(tea.KeyEnter)
	if !m.details || m.input.Focused() {
		t.Fatal("details did not gain focus")
	}
	if m.detail < 0 || m.rows[m.detail].href == "" {
		t.Fatal("enter should focus the first actionable row")
	}
	key(tea.KeyDown)
	if m.rows[m.detail].version == nil {
		t.Fatal("down should skip history headings and focus the version")
	}
	if cmd := key(tea.KeyEnter); cmd == nil || actions.shell.Value != "2" || actions.shell.Revision != rev {
		t.Fatal("wrong version dispatched", actions.shell)
	}
	old := m.detail
	m.Update(actionMsg{text: "Shell exited"})
	if m.detail != old || !m.details || m.selectedAttr() != "hello" {
		t.Fatal("selection changed on return")
	}
	key(tea.KeyUp)
	if m.rows[m.detail].href == "" {
		t.Fatal("up should skip history headings and focus the link")
	}
	cmd := key(tea.KeyEnter)
	if cmd == nil {
		t.Fatal("no link command")
	}
	result := cmd().(actionMsg)
	if result.err != nil || actions.link != "https://example.org/hello" || !m.details {
		t.Fatal(actions.link, result)
	}
	key(tea.KeyEsc)
	if m.details || !m.input.Focused() {
		t.Fatal("search did not regain focus")
	}
	if got := m.View(); !strings.Contains(got, "hello") || len(strings.Split(got, "\n")) != 23 {
		t.Fatal(got)
	}
}

func TestHistoryBuildSystems(t *testing.T) {
	const host, foreign = "aarch64-darwin", "x86_64-linux"
	m := New(context.Background(), nil, &fakeActions{}, nil, Options{AllSystems: true})
	m.system = host
	stable := &catalog.Current{Source: catalog.Stable, Entry: catalog.Entry{Version: "1", Meta: catalog.Meta{Platforms: []string{host}}}, Revision: catalog.Revision{Date: "2026-01-01"}}
	unstable := &catalog.Current{Source: catalog.Unstable, Entry: catalog.Entry{Version: "2", Meta: catalog.Meta{Platforms: []string{foreign}}}, Revision: catalog.Revision{Date: "2026-02-01"}}
	m.index = search.New([]catalog.Package{{Attr: "hello", Stable: stable, Unstable: unstable}})
	m.matches = []int{0}
	m.buildSystems = map[string][]string{"1": {host, foreign}, "2": {foreign}}
	m.builds[[2]string{"hello", foreign}] = []catalog.Version{{
		Attr: "hello", Value: "3", Source: catalog.Hydra, System: foreign,
		Revision: catalog.Revision{Date: "2026-03-01"},
	}}
	m.rebuildRows(false)
	m.details = true
	count := 0
	for i, r := range m.rows {
		if r.version == nil {
			continue
		}
		count++
		if next := m.rows[i+1]; !next.muted || next.actionKey() != "" || !strings.HasPrefix(next.text, "  Builds: ") || !strings.Contains(next.text, foreign) {
			t.Fatalf("missing muted system line for %s: %+v", r.version.Value, next)
		}
		m.detail = i
		if r.version.Value == "1" {
			if r.blocked || m.activate() == nil {
				t.Fatal("host version not launchable")
			}
		} else if !r.blocked || r.actionKey() != "" || m.activate() != nil {
			t.Fatalf("foreign version %s can be launched", r.version.Value)
		}
	}
	if count != 3 {
		t.Fatalf("got %d versions, want 3", count)
	}
	m.navigateActions("home")
	if m.rows[m.detail].version.Value != "1" {
		t.Fatal("foreign rows weren't skipped")
	}
	m.allSystems = false
	m.rebuildRows(true)
	count = 0
	for _, r := range m.rows {
		if r.muted {
			t.Fatal("unexpected system line in host mode")
		}
		if r.version != nil {
			count++
			if r.version.Value != "1" {
				t.Fatal("foreign version visible in host mode")
			}
		}
	}
	if count != 1 {
		t.Fatalf("got %d host versions, want one", count)
	}
}

func TestUnconfirmedHostPinAndLatestChannel(t *testing.T) {
	const host = "aarch64-darwin"
	m := New(context.Background(), nil, &fakeActions{}, nil, Options{AllSystems: true})
	m.system = host
	m.width = 120
	current := &catalog.Current{Source: catalog.Latest, Entry: catalog.Entry{Version: "1"}, Revision: catalog.Revision{Date: "2026-01-01"}}
	m.index = search.New([]catalog.Package{{Attr: "test", Latest: current}})
	m.matches = []int{0}
	m.buildSystems = map[string][]string{"1": {"x86_64-linux"}}
	before := m.resultLine(0, m.width)
	m.builds[[2]string{"test", host}] = []catalog.Version{{Attr: "test", Value: "2", System: host, Source: catalog.Hydra, Revision: catalog.Revision{Date: "2026-02-01"}}}
	if got := m.resultLine(0, m.width); got != before {
		t.Fatalf("Hydra changed channel column: %q → %q", before, got)
	}
	for _, all := range []bool{true, false} {
		m.allSystems = all
		m.rebuildRows(false)
		i := -1
		for j, r := range m.rows {
			if r.version != nil && r.version.Value == "1" {
				i = j
				break
			}
		}
		if i < 0 || m.rows[i].blocked {
			t.Fatalf("host pin became unavailable in all=%t", all)
		}
		m.detail = i
		if m.activate() == nil {
			t.Fatal("unconfirmed pin should launch")
		}
		k := m.rows[i].version.Key()
		m.shownSizes[k] = nixops.OutputInfo{Availability: nixops.NotInPublicCache}
		if !strings.Contains(m.detailLine(i, m.width), "May build") || !strings.Contains(m.outputNotice(k), "may build from source") {
			t.Fatal("missing build availability warning")
		}
	}
}

func TestResultHighlightCoversDescriptionAndColumns(t *testing.T) {
	renderer := lipgloss.NewRenderer(nil)
	renderer.SetColorProfile(termenv.TrueColor)
	renderer.SetHasDarkBackground(true)
	oldSelected, oldDesc := selected, selectedDescription
	selected = selected.Renderer(renderer)
	selectedDescription = selectedDescription.Renderer(renderer)
	t.Cleanup(func() { selected, selectedDescription = oldSelected, oldDesc })
	c := &catalog.Current{Entry: catalog.Entry{Version: "1.2.3", Meta: catalog.Meta{Description: "Some description"}}}
	p := catalog.Package{Attr: "test", Stable: c, Unstable: c, Latest: c}
	m := New(context.Background(), nil, &fakeActions{}, nil, Options{})
	m.index = search.New([]catalog.Package{p})
	m.matches = []int{0}
	_, col := resultColumnWidths(100)
	tail := selected.Render(" " + pad("1.2.3", col) + " " + pad("1.2.3", col) + " " + pad("1.2.3", col))
	if line := m.resultLine(0, 100); lipgloss.Width(line) != 100 || !strings.HasSuffix(line, tail) || !strings.Contains(line, selectedDescription.Render(pad("  Some description", 100-3*col-3-lipgloss.Width("› test")))) {
		t.Fatalf("incomplete highlight: %q", line)
	}
}

func TestHydraOutputOnlyAttachesToMatchingRevision(t *testing.T) {
	const host = "aarch64-darwin"
	const attr = "test"
	a := catalog.Revision{Commit: strings.Repeat("a", 40), Date: "2026-01-01"}
	b := catalog.Revision{Commit: strings.Repeat("b", 40), Date: "2026-02-01"}
	out := "/nix/store/" + strings.Repeat("a", 32) + "-test-1"
	m := New(context.Background(), nil, &fakeActions{}, nil, Options{})
	m.system = host
	m.index = search.New(catalog.Merge(map[catalog.Source]*catalog.Snapshot{
		catalog.Stable:  {Entries: map[string]catalog.Entry{attr: {Version: "1"}}, Revision: a},
		catalog.History: {Versions: map[string]map[string]int{attr: {"1": 0}}, Revisions: []catalog.Revision{b}},
	}, host, false))
	m.matches = []int{0}
	m.builds[[2]string{attr, host}] = []catalog.Version{{Attr: attr, Value: "1", Revision: a, Source: catalog.Hydra, StorePath: out, System: host}}
	m.rebuildRows(false)
	count := 0
	for _, r := range m.rows {
		if r.version == nil {
			continue
		}
		count++
		v := r.version
		if v.Revision == a && (v.StorePath != out || v.Key() == v.OutputKey()) {
			t.Fatal("expected exact output on matching pin", v)
		}
		if v.Revision == b && (v.StorePath != "" || v.Key() != v.OutputKey()) {
			t.Fatal("output leaked across pins", v)
		}
	}
	if count != 2 {
		t.Fatalf("got %d history rows", count)
	}
}

type fakeSizes struct{}

func (fakeSizes) Lookup(context.Context, catalog.Version, string, bool) nixops.OutputInfo {
	return nixops.OutputInfo{Availability: nixops.PublicCache}
}
func (fakeSizes) Index(context.Context, string, string) nixops.BuildIndex { return nixops.BuildIndex{} }

func TestUnresolvedHistoryOnlyChecksFocusedPin(t *testing.T) {
	m := New(context.Background(), nil, &fakeActions{}, fakeSizes{}, Options{})
	m.width, m.height, m.system = 120, 40, "aarch64-darwin"
	m.index = search.New([]catalog.Package{{Attr: "test"}})
	m.matches = []int{0}
	a := catalog.Version{Attr: "test", Value: "1", Source: catalog.History}
	b := catalog.Version{Attr: "test", Value: "2", Source: catalog.History}
	m.rows = []row{{version: &a}, {version: &b}}
	if cmd := m.startSizes(); cmd != nil {
		t.Fatal("unfocused history should not evaluate")
	}
	m.details, m.detail = true, 0
	first := m.startSizes()
	m.detail = 1
	second := m.startSizes()
	stale := first().(sizeMsg)
	if stale.ctx.Err() == nil {
		t.Fatal("leftover lookup was not canceled")
	}
	m.Update(stale)
	msg := second().(sizeMsg)
	if msg.key != b.OutputKey() || !msg.focused || msg.ctx.Err() != nil {
		t.Fatal(msg)
	}
}

func TestOptionSourcesShareResultAndKeepDefaults(t *testing.T) {
	m := New(context.Background(), nil, &fakeActions{}, nil, Options{SearchOptions: true})
	const name = "programs.test.enable"
	m.width = 120
	for _, s := range catalog.OptionSources {
		m.snapshots[s] = &catalog.Snapshot{Source: s, Options: []catalog.Option{{Name: name, Source: s, Description: "Description for " + s.Label(), Default: "default for " + s.Label()}}}
	}
	msg := m.buildIndex()().(indexMsg)
	m.index = msg.index
	if len(m.index.Packages) != 1 {
		t.Fatalf("wanted one result, got %d", len(m.index.Packages))
	}
	ids, err := m.index.Find(context.Background(), "Description for Home Manager")
	if err != nil || len(ids) != 1 {
		t.Fatalf("description missing: %v, %v", ids, err)
	}
	m.matches = ids
	if got := m.resultLine(0, 120); !strings.Contains(got, "[Stable, Unstable, Home Manager]") {
		t.Fatal(got)
	}
	m.rebuildRows(false)
	for _, s := range catalog.OptionSources {
		found := false
		for _, row := range m.rows {
			if row.text == "default for "+s.Label() {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing default for %s", s.Label())
		}
	}
}

func TestOptionDetailsScrollWithoutSelecting(t *testing.T) {
	o := catalog.Option{Name: "programs.test", Source: catalog.HomeManager, Description: strings.Repeat("Description line\n", 48), Default: "false"}
	m := New(context.Background(), nil, &fakeActions{}, nil, Options{SearchOptions: true})
	m.index = search.New([]catalog.Package{{Attr: o.Name, Options: []catalog.Option{o}}})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 23})
	m.Update(m.startSearch("")())
	key := func(k tea.KeyType) tea.Cmd { _, cmd := m.Update(tea.KeyMsg{Type: k}); return cmd }
	key(tea.KeyEnter)
	if !m.details || m.detail != -1 || m.detailTop != 0 {
		t.Fatal(m.details, m.detail, m.detailTop)
	}
	key(tea.KeyDown)
	if m.detail != -1 || m.detailTop != 1 {
		t.Fatal(m.detail, m.detailTop)
	}
	key(tea.KeyPgDown)
	_, height := m.panes()
	if m.detail != -1 || m.detailTop != 1+height {
		t.Fatal(m.detail, m.detailTop)
	}
	key(tea.KeyEnd)
	if m.detail != -1 || m.detailTop != len(m.rows)-height {
		t.Fatal(m.detail, m.detailTop)
	}
	if key(tea.KeyEnter) != nil {
		t.Fatal("option details must not activate a row")
	}
	if strings.Contains(m.detailLine(m.detailTop, m.width), "›") {
		t.Fatal("read-only details have a selection marker")
	}
	key(tea.KeyHome)
	if m.detailTop != 0 {
		t.Fatal(m.detailTop)
	}
}
