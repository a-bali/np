package search

import (
	"context"
	"slices"
	"testing"

	"np/internal/catalog"
)

func TestRankingAndRegex(t *testing.T) {
	idx := New([]catalog.Package{{Attr: "foobar"}, {Attr: "fbfoo"}, {Attr: "xfby"}, {Attr: "fb"}, {Attr: "alpha", Stable: &catalog.Current{Entry: catalog.Entry{Meta: catalog.Meta{Description: "A fast fb browser"}}}}})
	ctx := context.Background()
	check := func(query string, want ...string) {
		t.Helper()
		r, err := idx.Find(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, i := range r {
			got = append(got, idx.Packages[i].Attr)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%q: got %v, want %v", query, got, want)
		}
	}
	check("fb", "fb", "fbfoo", "xfby", "foobar", "alpha")
	check("alpha browser", "alpha")
	check("^fb", "fb", "fbfoo")
	check("fast.*browser", "alpha")
	check("[")
}

func TestRegexAndLiteralInSameResults(t *testing.T) {
	idx := New([]catalog.Package{{Attr: "foo.bar"}, {Attr: "foo-bar"}})
	got, err := idx.Find(context.Background(), "foo.bar")
	if err != nil || len(got) != 2 || idx.Packages[got[0]].Attr != "foo.bar" {
		t.Fatal(got, err)
	}
}
