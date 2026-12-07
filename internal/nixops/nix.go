package nixops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"np/internal/catalog"
)

var global = []string{"--extra-experimental-features", "nix-command flakes"}
var systemPattern = regexp.MustCompile(`^[a-z0-9_]+-[a-z0-9_]+$`)

type Runner struct {
	Binary string
	GOOS   string
}

func New() Runner { return Runner{Binary: "nix", GOOS: runtime.GOOS} }
func (r Runner) command(ctx context.Context, args ...string) *exec.Cmd {
	base := append([]string{}, global...)
	return exec.CommandContext(ctx, r.Binary, append(base, args...)...)
}
func output(cmd *exec.Cmd) ([]byte, error) {
	data, err := cmd.Output()
	if err == nil {
		return data, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		s := strings.TrimSpace(string(exit.Stderr))
		lines := strings.Split(s, "\n")
		if len(lines) > 6 {
			for i := len(lines) - 1; i >= 0; i-- {
				if reason := strings.TrimSpace(lines[i]); strings.HasPrefix(reason, "error: ") {
					return nil, fmt.Errorf("%w: %s", err, strings.TrimPrefix(reason, "error: "))
				}
			}
			s = strings.Join(lines[len(lines)-6:], "\n")
		}
		return nil, fmt.Errorf("%w: %s", err, s)
	}
	return nil, err
}
func (r Runner) System(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	b, err := output(r.command(ctx, "eval", "--raw", "--impure", "--expr", "builtins.currentSystem"))
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if !systemPattern.MatchString(v) {
		return "", fmt.Errorf("invalid Nix system %q", v)
	}
	return v, nil
}

// JSON is transported inside a Nix string; interpolation must be escaped too.
func quoteNix(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `${`, `\${`).Replace(s) + `"`
}
func expression(v catalog.Version, system string) (string, error) {
	return expressionAt(v, system, "")
}

func historyTree(rev catalog.Revision) string {
	pin, _ := json.Marshal(rev)
	return `builtins.fetchTree ({type = "github"; owner = "NixOS"; repo = "nixpkgs";} // builtins.removeAttrs (builtins.fromJSON ` + quoteNix(string(pin)) + `) ["date"])`
}

func expressionAt(v catalog.Version, system, sourcePath string) (string, error) {
	if !catalog.ValidCommit(v.Revision.Commit) || !systemPattern.MatchString(system) || v.Attr == "" || v.Value == "" {
		return "", errors.New("invalid pinned package selection")
	}
	if v.System != "" && v.System != system {
		return "", fmt.Errorf("selected build is for %s, not %s", v.System, system)
	}
	if v.StorePath != "" && !catalog.ValidStorePath(v.StorePath) {
		return "", errors.New("invalid pinned output path")
	}
	parts := strings.Split(v.Attr, ".")
	for _, p := range parts {
		if p == "" {
			return "", errors.New("invalid empty attribute component")
		}
	}
	args, _ := json.Marshal(struct {
		Attr      []string `json:"attr"`
		Version   string   `json:"version"`
		Label     string   `json:"label"`
		System    string   `json:"system"`
		StorePath string   `json:"storePath"`
	}{parts, v.Value, v.Attr, system, v.StorePath})
	fetch := `(builtins.getFlake "github:NixOS/nixpkgs/` + v.Revision.Commit + `").legacyPackages.${args.system}`
	if v.Source == catalog.History {
		source := `(` + historyTree(v.Revision) + `).outPath`
		if catalog.ValidStorePath(sourcePath) {
			source = `(builtins.storePath ` + quoteNix(sourcePath) + `)`
		}
		fetch = `import ` + source + ` { system = args.system; }`
	}
	return `let
 args = builtins.fromJSON ` + quoteNix(string(args)) + `;
 pkgs = ` + fetch + `;
 drv = builtins.foldl' (set: key: builtins.getAttr key set) pkgs args.attr;
 actual = toString (drv.version or (builtins.parseDrvName drv.name).version);
 in { pkg = if actual != args.version then throw
   ("np: " + args.label + " evaluates to " + actual + " on " + args.system + ", expected " + args.version)
   else if args.storePath != "" && toString drv.outPath != args.storePath then
     throw ("np: evaluated output does not match the selected Hydra build for " + args.label)
   else drv; }`, nil
}
func (r Runner) Shell(ctx context.Context, v catalog.Version, system string) (*exec.Cmd, error) {
	expr, err := expression(v, system)
	if err != nil {
		return nil, err
	}
	// exec bypasses interactive wrappers that would normally tag the prompt.
	// Keep the outer shell's labels when launching from another Nix shell.
	cmd := r.command(ctx, "shell", "--no-write-lock-file", "--impure", "--expr", expr, "pkg")
	packages := strings.Fields(os.Getenv("NIX_SHELL_PACKAGES"))
	label := strings.Join(strings.Fields(v.Attr+"@"+v.Value), "_")
	if !slices.Contains(packages, label) {
		packages = append(packages, label)
	}
	cmd.Env = append(cmd.Environ(), "IN_NIX_SHELL=impure", "NIX_SHELL_PACKAGES="+strings.Join(packages, " "))
	// The caller must give the command exclusive use of the terminal.
	return cmd, nil
}
func (r Runner) historySource(ctx context.Context, rev catalog.Revision) (string, error) {
	if !catalog.ValidCommit(rev.Commit) {
		return "", errors.New("invalid nixpkgs revision")
	}
	return r.evalStorePath(ctx, historyTree(rev), "outPath")
}

func (r Runner) OutputPath(ctx context.Context, v catalog.Version, system string) (string, error) {
	return r.outputPathAt(ctx, v, system, "")
}

func (r Runner) outputPathAt(ctx context.Context, v catalog.Version, system, sourcePath string) (string, error) {
	expr, err := expressionAt(v, system, sourcePath)
	if err != nil {
		return "", err
	}
	return r.evalStorePath(ctx, expr, "pkg.outPath")
}

func (r Runner) evalStorePath(ctx context.Context, expr, attr string) (string, error) {
	data, err := output(r.command(ctx, "eval", "--no-write-lock-file", "--raw", "--impure", "--expr", expr, attr))
	if err != nil {
		return "", err
	}
	path := strings.TrimSpace(string(data))
	if !strings.HasPrefix(path, "/nix/store/") || strings.ContainsAny(strings.TrimPrefix(path, "/nix/store/"), "/\r\n\x00") {
		return "", errors.New("unexpected Nix output path")
	}
	return path, nil
}
func (r Runner) Browser(ctx context.Context, href string) (*exec.Cmd, error) {
	u, err := url.Parse(href)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("not an HTTP(S) link")
	}
	var app string
	switch r.GOOS {
	case "darwin":
		app = "open"
	case "linux":
		app = "xdg-open"
	default:
		return nil, errors.New("browser opener not supported on this OS")
	}
	return exec.CommandContext(ctx, app, href), nil
}
