package catalog

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
)

func TestChannelPinCacheAndFallback(t *testing.T) {
	commit := strings.Repeat("a", 40)
	fail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			fmt.Fprint(w, `{"status":"success","data":{"result":[{"metric":{"channel":"nixos-26.11"}}]}}`)
		case "/nixos-26.11/git-revision":
			if fail {
				http.Error(w, "offline", 503)
				return
			}
			http.Redirect(w, r, "/pinned/git-revision", 302)
		case "/pinned/git-revision":
			fmt.Fprint(w, commit)
		case "/pinned/packages.json.br":
			b := brotli.NewWriter(w)
			fmt.Fprint(b, `{"version":"2","packages":{"hello":{"pname":"hello","version":"2.12","meta":{"homepage":"https://example.org","license":["MIT",{"spdxId":"GPL-3.0"}],"description":"Greeting"}}}}`)
			b.Close()
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	l := NewLoader(t.TempDir(), "")
	l.channels = server.URL
	l.status = server.URL + "/status"
	r := l.Load(context.Background(), Stable, nil, false, false)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	c := l.Cached(Stable)
	if c == nil || c.Revision.Commit != commit || c.Entries["hello"].Meta.License[1].SPDX != "GPL-3.0" {
		t.Fatalf("bad cache: %#v", c)
	}
	fail = true
	if r := l.Load(context.Background(), Stable, c, true, false); r.Err == nil || r.Snapshot != c {
		t.Fatalf("expected old snapshot and error: %#v", r)
	}
}

func TestHistoryTipAndMerge(t *testing.T) {
	revs := []Revision{{Commit: strings.Repeat("a", 40)}, {Commit: strings.Repeat("b", 40)}, {Commit: strings.Repeat("c", 40)}}
	index := historyIndex{RevisionCount: 2, Attrs: map[string]map[string]*int{"hello": {"2": nil}, "gone": {"1": nil}}}
	versions, err := resolveHistory(index, revs)
	if err != nil {
		t.Fatal(err)
	}
	packages := Merge(map[Source]*Snapshot{History: {Versions: versions, Revisions: revs}, Stable: {Entries: map[string]Entry{"hello": {Version: "2"}}, Revision: revs[2]}}, "", true)
	if len(packages) != 1 || packages[0].Attr != "hello" {
		t.Fatal(packages)
	}
	for _, p := range packages {
		v := p.Versions()
		if p.Attr == "hello" && (len(v) != 2 || v[0].Source != Stable || v[1].Revision != revs[1]) {
			t.Fatalf("incorrect version rows: %#v", v)
		}
	}
	bad := 2
	index.Attrs["hello"]["3"] = &bad
	if _, err := resolveHistory(index, revs); err == nil {
		t.Fatal("accepted out-of-range offset")
	}
}
