package nixops

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"np/internal/catalog"
)

type indexTransport func(*http.Request) (*http.Response, error)

func (f indexTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestExactOutputAvailability(t *testing.T) {
	const path = "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-test-1"
	v := catalog.Version{Attr: "test", Value: "1", StorePath: path}
	binary := filepath.Join(t.TempDir(), "nix")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nif [ \"$NP_TEST_STORE\" = missing ]; then\n printf '%s\\n' '{\""+path+"\":null}'\n exit 1\nfi\nprintf '%s\\n' '{\""+path+"\":{\"narSize\":200}}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		local  string
		code   int
		status Availability
	}{
		{"present", 404, InStore}, {"missing", 200, PublicCache}, {"missing", 404, NotInPublicCache}, {"missing", 503, CheckFailed},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			t.Setenv("NP_TEST_STORE", tc.local)
			s := NewSizes(Runner{Binary: binary}, "", false)
			s.Client.Transport = indexTransport(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader("StorePath: " + path + "\nNarSize: 200\nFileSize: 50\n"))}, nil
			})
			got := s.Lookup(context.Background(), v, "aarch64-darwin", false)
			if got.Availability != tc.status {
				t.Fatalf("got %q, want %q", got.Availability, tc.status)
			}
			if (tc.status == InStore || tc.status == PublicCache) && (got.Installed == nil || *got.Installed != 200) {
				t.Fatal(got)
			}
		})
	}
	s := NewSizes(Runner{Binary: binary}, "", true)
	if got := s.Lookup(context.Background(), v, "aarch64-darwin", false); got.Availability != Offline {
		t.Fatal(got)
	}
}

func TestBuildIndexOnlyReportsConfirmedSystems(t *testing.T) {
	s := NewSizes(New(), "", false)
	s.Client.Transport = indexTransport(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.Path {
		case "/meta-aarch64-darwin/he.json":
			body = `{"attrs":{"hello":{"1":{"d":"indexed","ok":1,"fs":42},"2":{"d":"evaluated"}}}}`
		case "/meta-x86_64-linux/he.json":
			body = `{"attrs":{"hello":{"1":{"d":"old","ok":0},"2":{"d":"indexed","ok":1,"fs":900}}}}`
		default:
			return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	idx := s.Index(context.Background(), "hello", "aarch64-darwin")
	want := map[string][]string{"1": {"aarch64-darwin"}, "2": {"x86_64-linux"}}
	if !reflect.DeepEqual(idx.Systems, want) {
		t.Fatalf("got %#v, want %#v", idx.Systems, want)
	}
	if idx.Sizes["1"].Download == nil || *idx.Sizes["1"].Download != 42 || !idx.Sizes["2"].Empty() {
		t.Fatal(idx.Sizes)
	}
}
