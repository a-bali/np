package catalog

import (
	"strings"
	"testing"
	"time"
)

func TestOptionsSourcesAndValues(t *testing.T) {
	nix, err := parseNixOSOptions(strings.NewReader(`{"programs.test.enable":{"description":"Test service", "default":{"_type":"literalExpression","text":"false"},"example":true}}`), NixOS)
	if err != nil || len(nix) != 1 || nix[0] != (Option{"programs.test.enable", NixOS, "Test service", "false", "true"}) {
		t.Fatal(nix, err)
	}
	home, err := parseHomeOptions(strings.NewReader(`<h2 id="opt-programs.test.enable"><a>programs.test.enable</a></h2><p>Home <em>test</em>.</p><p><em>Default:</em></p><pre>{
  enable = false;
}</pre><p><em>Example:</em> <code>true</code></p><p><em>Declared by:</em></p><ul><li>source</li></ul><h2 id="opt-foo">foo</h2><p>Next</p>`))
	if err != nil || len(home) != 2 || home[0] != (Option{"programs.test.enable", HomeManager, "Home test.", "{\n  enable = false;\n}", "true"}) || home[0].Key() == nix[0].Key() {
		t.Fatal(home, err)
	}
	l := NewLoader(t.TempDir(), "")
	snap := &Snapshot{Source: HomeManager, Options: home, Fetched: time.Now()}
	if err := save(l.cachePath(HomeManager), snap); err != nil {
		t.Fatal(err)
	}
	if got := l.Cached(HomeManager); got == nil || len(got.Options) != 2 || got.Options[0] != home[0] {
		t.Fatal(got)
	}
}
