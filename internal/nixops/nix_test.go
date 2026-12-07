package nixops

import (
	"context"
	"strings"
	"testing"

	"np/internal/catalog"
)

func TestPinnedCommands(t *testing.T) {
	rev := strings.Repeat("a", 40)
	v := catalog.Version{Attr: `some.${builtins.abort "bad"}`, Value: "1.2", Source: catalog.Stable, Revision: catalog.Revision{Commit: rev}}
	r := New()
	command, err := r.Shell(context.Background(), v, "aarch64-darwin")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(command.Args, " ")
	for _, s := range []string{"github:NixOS/nixpkgs/" + rev, "actual != args.version", `\${builtins.abort`, `--expr`} {
		if !strings.Contains(args, s) {
			t.Fatalf("missing %q in %s", s, args)
		}
	}
	v.Source = catalog.History
	e, err := expression(v, "aarch64-darwin")
	if err != nil || !strings.Contains(e, "import (builtins.fetchTree") {
		t.Fatal(e, err)
	}
	v.Revision.Commit = "master"
	if _, err := expression(v, "aarch64-darwin"); err == nil {
		t.Fatal("accepted mutable revision")
	}
}
func TestShellPromptLabels(t *testing.T) {
	t.Setenv("IN_NIX_SHELL", "")
	t.Setenv("NIX_SHELL_PACKAGES", "ripgrep hello@2.12.3")
	v := catalog.Version{Attr: "hello", Value: "2.12.3", Source: catalog.Stable, Revision: catalog.Revision{Commit: strings.Repeat("a", 40)}}
	for _, tc := range []struct{ version, want string }{
		{"2.12.3", "ripgrep hello@2.12.3"},
		{"2.12.1", "ripgrep hello@2.12.3 hello@2.12.1"},
	} {
		v.Value = tc.version
		cmd, err := New().Shell(context.Background(), v, "aarch64-darwin")
		if err != nil {
			t.Fatal(err)
		}
		for _, pair := range []string{"IN_NIX_SHELL=impure", "NIX_SHELL_PACKAGES=" + tc.want} {
			found := false
			for _, env := range cmd.Environ() {
				if env == pair {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("missing %q in shell environment", pair)
			}
		}
	}
}

func TestNarInfoExactPath(t *testing.T) {
	path := "/nix/store/" + strings.Repeat("a", 32) + "-hello-1"
	body := "StorePath: " + path + "\nFileSize: 123\nNarSize: 456\n"
	if s := parseNarInfo(strings.NewReader(body), path); !s.Complete() || *s.Download != 123 || *s.Installed != 456 {
		t.Fatal(s)
	}
	if s := parseNarInfo(strings.NewReader(body), path+"x"); !s.Empty() {
		t.Fatal(s)
	}
}
func TestBrowserArguments(t *testing.T) {
	for os, app := range map[string]string{"linux": "xdg-open", "darwin": "open"} {
		r := Runner{GOOS: os}
		c, err := r.Browser(context.Background(), "https://example.org/a?b=c")
		if err != nil || len(c.Args) != 2 || c.Args[0] != app {
			t.Fatal(c, err)
		}
		if _, err := r.Browser(context.Background(), "file:///etc/passwd"); err == nil {
			t.Fatal("accepted file URI")
		}
	}
}
