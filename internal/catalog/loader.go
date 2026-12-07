package catalog

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/andybalholm/brotli"
)

var stablePattern = regexp.MustCompile(`^nixos-[0-9]{2}\.[0-9]{2}$`)
var commitPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)

func ValidCommit(s string) bool { return commitPattern.MatchString(s) }

const ttl = 12 * time.Hour
const snapshotLimit = 256 << 20

// Current channel dumps expand to about 400 MiB. This bound applies only
// to the streaming upstream parser; normalized snapshots have fewer fields.
const channelLimit = 1 << 30

type Loader struct {
	CacheDir                      string
	StableChannel                 string
	Client                        *http.Client
	channels, status, github, raw string
}

func NewLoader(cache, stable string) *Loader {
	return &Loader{CacheDir: cache, StableChannel: stable, Client: &http.Client{Timeout: 90 * time.Second}, channels: "https://channels.nixos.org", status: "https://prometheus.nixos.org/api/v1/query", github: "https://api.github.com", raw: "https://raw.githubusercontent.com"}
}

type Loaded struct {
	Source   Source
	Snapshot *Snapshot
	Err      error
}

func (l *Loader) cachePath(source Source) string {
	key := strings.ReplaceAll(strings.ToLower(string(source)), " ", "-")
	if (source == Stable || source == NixOSStable) && stablePattern.MatchString(l.StableChannel) {
		key += "-" + l.StableChannel
	}
	return filepath.Join(l.CacheDir, "catalog-v2-"+key+".jsonl.gz")
}
func (l *Loader) Cached(source Source) *Snapshot {
	if l.CacheDir == "" {
		return nil
	}
	f, err := os.Open(l.cachePath(source))
	if err != nil {
		return nil
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil
	}
	defer z.Close()
	d := json.NewDecoder(io.LimitReader(z, channelLimit))
	var s Snapshot
	if d.Decode(&s) != nil || s.Source != source || (!source.IsOptions() && !ValidCommit(s.Revision.Commit)) || s.Fetched.IsZero() {
		return nil
	}
	if source.IsOptions() {
		var extra json.RawMessage
		if len(s.Options) == 0 || d.Decode(&extra) != io.EOF {
			return nil
		}
	} else if source == History {
		var extra json.RawMessage
		if len(s.Versions) == 0 || len(s.Revisions) == 0 || d.Decode(&extra) != io.EOF {
			return nil
		}
		for _, versions := range s.Versions {
			for _, i := range versions {
				if i < 0 || i >= len(s.Revisions) {
					return nil
				}
			}
		}
	} else {
		s.Entries = make(map[string]Entry)
		for {
			var p cacheEntry
			err := d.Decode(&p)
			if err == io.EOF {
				break
			}
			if err != nil || p.Attr == "" {
				return nil
			}
			s.Entries[p.Attr] = p.Value
		}
		if len(s.Entries) == 0 {
			return nil
		}
	}
	if d.InputOffset() >= channelLimit {
		return nil
	}
	return &s
}
func (l *Loader) Load(ctx context.Context, source Source, cached *Snapshot, force, offline bool) Loaded {
	r := Loaded{Source: source, Snapshot: cached}
	if offline {
		if cached == nil {
			r.Err = errors.New("no offline cache")
		}
		return r
	}
	if !force && cached != nil && time.Since(cached.Fetched) < ttl {
		return r
	}
	var s *Snapshot
	var err error
	switch {
	case source.IsOptions():
		s, err = l.loadOptions(ctx, source)
	case source == History:
		s, err = l.history(ctx, cached)
	default:
		s, err = l.current(ctx, source, cached)
	}
	if err != nil {
		r.Err = err
		return r
	}
	s.Fetched = time.Now().UTC()
	r.Snapshot = s
	if l.CacheDir != "" {
		if err := save(l.cachePath(source), s); err != nil {
			r.Err = fmt.Errorf("cache write: %w", err)
		}
	}
	return r
}

type cacheEntry struct {
	Attr  string `json:"attr"`
	Value Entry  `json:"value"`
}

func save(path string, s *Snapshot) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".snapshot-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	z, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		f.Close()
		return err
	}
	enc := json.NewEncoder(z)
	header := *s
	header.Entries = nil
	err = enc.Encode(header)
	for attr, entry := range s.Entries {
		if err != nil {
			break
		}
		err = enc.Encode(cacheEntry{attr, entry})
	}
	if err := errors.Join(err, z.Close(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func decode(r io.Reader, v any) error {
	d := json.NewDecoder(io.LimitReader(r, snapshotLimit+1))
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.InputOffset() > snapshotLimit {
		return errors.New("catalog exceeds size limit")
	}
	return nil
}
func (l *Loader) get(ctx context.Context, uri string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "np-nix-package-browser")
	resp, err := l.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", req.URL.Host, resp.Status)
	}
	return resp, nil
}
func (l *Loader) getJSON(ctx context.Context, uri string, v any) error {
	resp, err := l.get(ctx, uri)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decode(resp.Body, v)
}
func (l *Loader) stable(ctx context.Context) (string, error) {
	if l.StableChannel != "" {
		if !stablePattern.MatchString(l.StableChannel) {
			return "", errors.New("stable channel must look like nixos-26.11")
		}
		return l.StableChannel, nil
	}
	var result struct {
		Status string
		Data   struct {
			Result []struct{ Metric struct{ Channel string } }
		}
	}
	q := url.Values{"query": {`channel_revision{status="stable",variant="primary"}`}}
	if err := l.getJSON(ctx, l.status+"?"+q.Encode(), &result); err != nil {
		return "", fmt.Errorf("discover stable: %w", err)
	}
	var channels []string
	for _, r := range result.Data.Result {
		if stablePattern.MatchString(r.Metric.Channel) {
			channels = append(channels, r.Metric.Channel)
		}
	}
	if result.Status != "success" || len(channels) == 0 {
		return "", errors.New("official feed returned no stable channel (try -stable)")
	}
	sort.Strings(channels)
	return channels[len(channels)-1], nil
}
func (l *Loader) current(ctx context.Context, source Source, cached *Snapshot) (*Snapshot, error) {
	channel := "nixos-unstable"
	if source == Stable {
		var err error
		channel, err = l.stable(ctx)
		if err != nil {
			return nil, err
		}
	}
	if source == Latest {
		channel = "nixos-unstable-small"
	}
	resp, err := l.get(ctx, l.channels+"/"+channel+"/git-revision")
	if err != nil {
		return nil, err
	}
	base := *resp.Request.URL
	var date string
	if t, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil {
		date = t.UTC().Format("2006-01-02")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	commit := strings.TrimSpace(string(raw))
	if !ValidCommit(commit) {
		return nil, errors.New("invalid channel commit")
	}
	if cached != nil && cached.Revision.Commit == commit && cached.Channel == channel {
		copy := *cached
		copy.Revision.Date = date
		return &copy, nil
	}
	base.Path = strings.TrimSuffix(base.Path, "git-revision") + "packages.json.br"
	base.RawPath = ""
	base.RawQuery = ""
	resp, err = l.get(ctx, base.String())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	entries, err := parsePackages(brotli.NewReader(io.LimitReader(resp.Body, 64<<20)))
	if err != nil {
		return nil, err
	}
	return &Snapshot{Source: source, Channel: channel, Revision: Revision{Commit: commit, Date: date}, Entries: entries}, nil
}

// Decode one package at a time: the expanded catalog is much larger than its useful fields.
func parsePackages(r io.Reader) (map[string]Entry, error) {
	entries := make(map[string]Entry)
	d := json.NewDecoder(io.LimitReader(r, channelLimit))
	expect := func(want json.Delim) error {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		if tok != want {
			return fmt.Errorf("catalog: expected %q", want)
		}
		return nil
	}
	if err := expect('{'); err != nil {
		return nil, err
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, err
		}
		if key != "packages" {
			var discard json.RawMessage
			if err := d.Decode(&discard); err != nil {
				return nil, err
			}
			continue
		}
		if err := expect('{'); err != nil {
			return nil, err
		}
		for d.More() {
			attr, err := d.Token()
			if err != nil {
				return nil, err
			}
			var raw json.RawMessage
			if err := d.Decode(&raw); err != nil {
				return nil, err
			}
			var p Entry
			// A stray metadata type need not hide a package or invalidate a whole source.
			if err := json.Unmarshal(raw, &p); err != nil && p.Version == "" {
				continue
			}
			if p.Version == "" && p.Pname != "" {
				p.Version = strings.TrimPrefix(p.Name, p.Pname+"-")
				if p.Version == p.Name {
					p.Version = ""
				}
			}
			entries[attr.(string)] = p
		}
		if err := expect('}'); err != nil {
			return nil, err
		}
	}
	if err := expect('}'); err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("empty channel catalog")
	}
	return entries, nil
}

const historyRepo = "fzakaria/nixpkgs-multiverse"

type historyIndex struct {
	RevisionCount int                        `json:"revisionCount"`
	Attrs         map[string]map[string]*int `json:"attrs"`
}

func (l *Loader) history(ctx context.Context, cached *Snapshot) (*Snapshot, error) {
	var head struct{ SHA string }
	if err := l.getJSON(ctx, l.github+"/repos/"+historyRepo+"/commits/main", &head); err != nil {
		return nil, err
	}
	if !ValidCommit(head.SHA) {
		return nil, errors.New("invalid multiverse commit")
	}
	if cached != nil && cached.Revision.Commit == head.SHA {
		copy := *cached
		return &copy, nil
	}
	base := l.raw + "/" + historyRepo + "/" + head.SHA
	var index historyIndex
	if err := l.getJSON(ctx, base+"/index/versions.json", &index); err != nil {
		return nil, err
	}
	var revisions []Revision
	if err := l.getJSON(ctx, base+"/revisions.json", &revisions); err != nil {
		return nil, err
	}
	versions, err := resolveHistory(index, revisions)
	if err != nil {
		return nil, err
	}
	return &Snapshot{Source: History, Revision: Revision{Commit: head.SHA}, Revisions: revisions, Versions: versions}, nil
}
func resolveHistory(index historyIndex, revisions []Revision) (map[string]map[string]int, error) {
	if index.RevisionCount <= 0 || index.RevisionCount > len(revisions) || len(index.Attrs) == 0 {
		return nil, errors.New("inconsistent historical index")
	}
	for _, r := range revisions[:index.RevisionCount] {
		if !ValidCommit(r.Commit) {
			return nil, errors.New("invalid historical commit")
		}
	}
	versions := make(map[string]map[string]int, len(index.Attrs))
	for attr, rows := range index.Attrs {
		entries := make(map[string]int, len(rows))
		for version, offset := range rows {
			i := index.RevisionCount - 1
			if offset != nil {
				i = *offset
			}
			if i < 0 || i >= index.RevisionCount {
				return nil, fmt.Errorf("invalid historical offset for %s", attr)
			}
			entries[version] = i
		}
		versions[attr] = entries
	}
	return versions, nil
}
