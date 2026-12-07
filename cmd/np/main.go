package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"np/internal/catalog"
	"np/internal/nixops"
	"np/internal/tui"
)

// Set by release builds and the Nix flake.
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "np:", err)
		os.Exit(1)
	}
}
func run() error {
	var options tui.Options
	var stable, cache string
	var showVersion bool
	f := flag.NewFlagSet("np", flag.ContinueOnError)
	f.Usage = func() {
		fmt.Fprintln(f.Output(), "Usage: np [flags] [initial search]\nBrowse Nix packages and launch an interactive shell with a pinned version.")
		f.PrintDefaults()
	}
	f.BoolVar(&showVersion, "version", false, "print version and exit")
	f.BoolVar(&options.SearchOptions, "options", false, "start in NixOS stable, unstable, and Home Manager option search")
	f.BoolVar(&options.AllSystems, "all-architectures", false, "include packages from all architectures in search")
	f.BoolVar(&options.Refresh, "refresh", false, "refresh catalogs on startup")
	f.BoolVar(&options.Offline, "offline", false, "only use cached catalogs and sizes (Nix shells still follow normal Nix network rules)")
	f.StringVar(&stable, "stable", "", "override the stable channel (e.g. nixos-26.11)")
	f.StringVar(&cache, "cache-dir", "", "override the platform user cache directory")
	if err := f.Parse(os.Args[1:]); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if showVersion {
		fmt.Println("np " + version)
		return nil
	}
	if options.Refresh && options.Offline {
		return fmt.Errorf("-refresh and -offline cannot be used together")
	}
	options.Query = strings.Join(f.Args(), " ")
	if cache == "" {
		if root, err := os.UserCacheDir(); err == nil {
			cache = filepath.Join(root, "np")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := nixops.New()
	model := tui.New(ctx, catalog.NewLoader(cache, stable), r, nixops.NewSizes(r, cache, options.Offline), options)
	_, err := tea.NewProgram(model, tea.WithContext(ctx), tea.WithAltScreen()).Run()
	return err
}
