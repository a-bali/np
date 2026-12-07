# np

Search Nix packages and NixOS and Home Manager options in a terminal. Compare
versions and sizes, then open a shell with the exact selected package version.

![np package search showing GNU Hello results and pinned version history](docs/screenshot.png)

## Install or run

Requires `nix` on `PATH` and an interactive terminal on macOS or Linux.

**Nix flake:** From a checkout, run `nix run .#np -- hello` or build with
`nix build .#np` and run `./result/bin/np`. To run the tagged release from GitHub:

```sh
nix run github:a-bali/np/v0.1.0#np -- hello
```

If flake commands are disabled, add `--extra-experimental-features 'nix-command flakes'`
after `nix`.

**Release archive:** From [GitHub Releases](https://github.com/a-bali/np/releases), download the
`np_0.1.0_<os>_<arch>.tar.gz` archive for your system and `SHA256SUMS`.
Choose `darwin` for macOS or `linux` for Linux, and `arm64` for Apple Silicon
or other AArch64 machines, `amd64` for Intel/AMD x86-64. Verify the archive’s
SHA-256 against `SHA256SUMS` (`sha256sum` on Linux, `shasum -a 256` on macOS),
then unpack it and put the `np` binary on `PATH`.

## Quick start

```sh
np ripgrep
np '^python3(\.|$)'
np -options services.openssh
np -all-architectures
np -offline
```

The first run downloads catalog snapshots. Later runs use the local cache and
refresh stale sources in the background. Press Enter to focus details, select
a history row, then press Enter again to open the pinned shell. Exit the shell
to return to `np`.

## Keys

| Key | Action |
| --- | --- |
| Type | Search names and descriptions using fuzzy matching and Go regex together |
| `Ctrl+O` | Switch between packages and options |
| `Ctrl+A` | Toggle host-only/all architectures in package search |
| `↑` / `↓` | Move between results or actionable package details; scroll option details without selecting |
| `PgUp` / `PgDn`, `Home` / `End` | Page through the focused pane or jump to its ends (first/last action in package details) |
| `Enter` in results | Focus the selected result’s details |
| `Enter` on a history row | Launch an interactive `nix shell`; exit it to return |
| `Enter` on a link | Ask the OS to open the link while `np` stays active |
| `Esc` | Return focus to search |
| `F5` | Refresh the active catalogs and clear stored lookup results |
| `Ctrl+C` | Quit `np` |

Fuzzy matching is case-insensitive. Exact matches rank above prefixes,
substrings, subsequences, and description-only hits. A valid Go regex adds
matches to those same results; use `(?i)` for case-insensitive regex. An
incomplete regex is treated as fuzzy/literal input rather than a search error.

## Catalogs and sizes

- **Packages:** Stable and Unstable are the official primary stable channel
  and `nixos-unstable`. **Latest channel** compares `nixos-unstable` and
  `nixos-unstable-small`, with stable as a fallback. The `small` channel advances
  after fewer binary packages have been built; it does not mean smaller package
  outputs. Hydra builds appear only in history. History-only attributes are
  excluded. The host filter excludes
  packages explicitly incompatible with the active Nix system; missing
  platform metadata does not exclude a package.
- **Options:** Search the current NixOS stable release, `nixos-unstable`, and
  the published Home Manager manual together. Each option name appears once,
  with labels for the sources that contain it. Details keep each source’s
  description, default, and example separate so differences are visible.
- **History:** The table includes current revisions, the versions indexed by
  [nixpkgs-multiverse](https://github.com/fzakaria/nixpkgs-multiverse), and recent
  successful `nixpkgs/unstable` Hydra builds for the selected package when Hydra
  exposes the job and its revision. It is not a complete list of Hydra builds
  or every nixpkgs commit. Different pins can have the same version string.
  Host mode hides explicitly incompatible pins and Hydra rows for other
  systems. In all-architectures mode (`Ctrl+A`), those rows are dimmed and
  cannot be launched. Each version lists known build systems on a second line,
  based on Multiverse, recent Hydra builds, and exact host output lookups.
  Indexed builds may be from a different revision. A missing host build in the
  index does not prevent trying a host pin. Sizes and launches use the local
  Nix system.
- **Sizes:** Download is the compressed binary-cache download for the main
  output; Installed is that output’s uncompressed NAR size. Neither includes
  the recursive runtime closure or measures incremental disk usage. `≈` marks
  a quick estimate from the indexed build of that version on the host system.
  Where the exact output path can be resolved, `np` looks up its binary-cache
  metadata directly. `…` means checking; `—` means no size to show. The selected
  version explains whether its exact main output is already **In store**,
  listed in the **Public cache**, or **May build** (not found in either). It also
  distinguishes unchecked, offline, timeout, and evaluation/check failures,
  including unfree packages refused by Nix. Selecting a timed-out row retries
  the check with more time for Nix evaluation.
  This is not a full build plan: other substituters or remote builders may be
  configured, and dependencies may need builds even when the main output is
  cached. Browsing never realizes packages, though Nix may fetch sources to
  resolve output paths. Historical rows with a known Hydra output can be checked
  without evaluating nixpkgs. Other historical pins stay **Not checked** until
  selected; moving away cancels the previous lookup. The history date is the
  revision date (Hydra evaluation date for Hydra-only rows), not the upstream
  release date. A historical lookup reports source-fetch, evaluation, and cache
  timeouts separately, and identifies pins Nix marks as broken.
- **Shells:** Launches pin nixpkgs and check the package version; Hydra rows
  also verify the output path. `np` follows local Nix configuration and does
  not pick another version, relax policy, or edit profiles, system settings,
  or project flakes.
- **Cache:** Catalogs refresh independently after 12 hours or on demand.
  Failed refreshes leave the previous snapshot available. Use `-cache-dir`
  to override the platform user cache directory and `-stable nixos-26.11` to
  override stable-channel discovery. `-offline` only uses cached browsing
  data; it does not change Nix’s network policy for an explicit shell launch.

## Development

Install [devenv](https://devenv.sh/getting-started/) to use the project’s Go environment.

```sh
devenv shell -- np-run hello
devenv shell -- np-fmt
devenv shell -- np-test
devenv test
```

## Cutting a release

Update the version in `flake.nix`, run `devenv test`, and check the flake with
`nix flake check` and `nix run .#np -- -version`. After committing the release,
push a matching annotated tag (for example `v0.1.0`). GitHub Actions tests the
code, packages Linux and macOS binaries for amd64 and arm64, and publishes the
four archives and `SHA256SUMS` to GitHub Releases. To build the same archive
layout locally, run `devenv shell -- bash scripts/package-release.sh v0.1.0 dist`.

The catalog approach is inspired by [nix-search-tv](https://github.com/3timeslazy/nix-search-tv),
[lazyflakes](https://github.com/MaJDa-sh/lazyflakes), and nixpkgs-multiverse.
