package catalog

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecentSuccessfulHydraBuild(t *testing.T) {
	rev := strings.Repeat("a", 40)
	store := "/nix/store/" + strings.Repeat("a", 32) + "-my-tool-3.1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/latestbuilds":
			if r.URL.Query().Get("job") != "my-tool.aarch64-darwin" {
				t.Error(r.URL)
			}
			fmt.Fprint(w, `[{"id":9,"system":"aarch64-darwin","job":"my-tool.aarch64-darwin","nixname":"my-tool-4.0","buildstatus":1},{"id":8,"system":"aarch64-darwin","job":"my-tool.aarch64-darwin","nixname":"my-tool-3.1","buildstatus":0},{"id":7,"system":"x86_64-linux","job":"my-tool.x86_64-linux","nixname":"my-tool-2.0","buildstatus":0}]`)
		case "/build/8":
			fmt.Fprintf(w, `{"id":8,"system":"aarch64-darwin","job":"my-tool.aarch64-darwin","nixname":"my-tool-3.1","buildstatus":0,"jobsetevals":[12],"buildoutputs":{"out":{"path":%q}}}`, store)
		case "/eval/12":
			fmt.Fprintf(w, `{"id":12,"timestamp":1750000000,"jobsetevalinputs":{"nixpkgs":{"uri":"https://github.com/NixOS/nixpkgs.git","revision":%q}}}`, rev)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	got := recentBuilds(context.Background(), server.Client(), server.URL, "my-tool", "aarch64-darwin")
	if len(got) != 1 || got[0].Value != "3.1" || got[0].Source != Hydra || got[0].Revision.Commit != rev || got[0].StorePath != store {
		t.Fatal(got)
	}
}

func TestArchitectureAndLatestSnapshot(t *testing.T) {
	darwin := Meta{Platforms: []string{"aarch64-darwin"}}
	linux := Meta{Platforms: []string{"x86_64-linux"}}
	excluded := Meta{Platforms: []string{"aarch64-darwin"}, BadPlatforms: []string{"aarch64-darwin"}}
	snapshots := map[Source]*Snapshot{
		Stable:   {Revision: Revision{Date: "2026-03-01"}, Entries: map[string]Entry{"hi": {Version: "1.2", Meta: darwin}, "linuxOnly": {Version: "2", Meta: linux}, "bad": {Version: "1", Meta: excluded}, "unknown": {Version: "5"}}},
		Unstable: {Revision: Revision{Date: "2026-02-01"}, Entries: map[string]Entry{"hi": {Version: "1.3", Meta: darwin}}},
		Latest:   {Revision: Revision{Date: "2026-02-02"}, Entries: map[string]Entry{"hi": {Version: "1.4", Meta: darwin}, "new": {Version: "1", Meta: darwin}}},
		History:  {Versions: map[string]map[string]int{"gone": {"1": 0}}, Revisions: []Revision{{Commit: strings.Repeat("a", 40)}}},
	}
	got := Merge(snapshots, "aarch64-darwin", false)
	if len(got) != 3 {
		t.Fatal(got)
	}
	foundUnknown := false
	for _, p := range got {
		if p.Attr == "unknown" {
			foundUnknown = true
		}
		if p.Attr == "hi" && p.LatestVersion() != "1.4" {
			t.Fatal(p)
		}
	}
	if !foundUnknown {
		t.Fatal("unknown platform should remain searchable")
	}
	if all := Merge(snapshots, "aarch64-darwin", true); len(all) != 5 {
		t.Fatal(all)
	}
}
