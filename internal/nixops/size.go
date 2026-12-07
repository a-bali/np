package nixops

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"np/internal/catalog"
)

type Size struct {
	Download  *uint64 `json:"download"`
	Installed *uint64 `json:"installed"`
}

func (s Size) Empty() bool    { return s.Download == nil && s.Installed == nil }
func (s Size) Complete() bool { return s.Download != nil && s.Installed != nil }

// Availability describes the exact main output, not the dependency closure.
type Availability string

const (
	InStore          Availability = "In store"
	PublicCache      Availability = "Public cache"
	NotInPublicCache Availability = "May build"
	LookupTimeout    Availability = "Eval timed out"
	SourceTimeout    Availability = "Source fetch timed out"
	CacheTimeout     Availability = "Cache check timed out"
	StoreTimeout     Availability = "Store check timed out"
	SourceFailed     Availability = "Source fetch failed"
	BrokenBlocked    Availability = "Marked broken"
	EvalFailed       Availability = "Eval failed"
	UnfreeBlocked    Availability = "Unfree blocked"
	CheckFailed      Availability = "Check failed"
	Offline          Availability = "Offline"
)

func (a Availability) TimedOut() bool {
	return a == LookupTimeout || a == SourceTimeout || a == CacheTimeout || a == StoreTimeout
}

type OutputInfo struct {
	Size
	Availability Availability
	Detail       string
}

type sizeRecord struct {
	Size
	Fetched time.Time
	Path    string `json:"-"` // Reuse only within this run, not across Nix policy changes.
}
type shardRow struct {
	Digest    string  `json:"d"`
	OK        int     `json:"ok"`
	Download  *uint64 `json:"fs"`
	Installed *uint64 `json:"ns"`
}
type shard struct {
	Attrs map[string]map[string]shardRow `json:"attrs"`
}
type shardRecord struct {
	shard
	fetched time.Time
}
type shardFlight struct{ done chan struct{} }

type Sizes struct {
	Runner   Runner
	CacheDir string
	Client   *http.Client
	Offline  bool
	mu       sync.Mutex
	records  map[string]sizeRecord
	shards   map[string]shardRecord
	flights  map[string]shardFlight
}

func NewSizes(r Runner, cacheDir string, offline bool) *Sizes {
	s := &Sizes{Runner: r, CacheDir: cacheDir, Client: &http.Client{Timeout: 4 * time.Second}, Offline: offline, records: map[string]sizeRecord{}, shards: map[string]shardRecord{}, flights: map[string]shardFlight{}}
	if cacheDir != "" {
		if f, err := os.Open(s.cachePath()); err == nil {
			var records map[string]sizeRecord
			if json.NewDecoder(io.LimitReader(f, 16<<20)).Decode(&records) == nil && records != nil {
				s.records = records
			}
			f.Close()
		}
	}
	return s
}
func (s *Sizes) cachePath() string { return filepath.Join(s.CacheDir, "sizes-v2.json") }
func (s *Sizes) Lookup(ctx context.Context, v catalog.Version, system string, focused bool) OutputInfo {
	key := system + "\x00" + v.OutputKey()
	s.mu.Lock()
	old := s.records[key]
	s.mu.Unlock()
	info := OutputInfo{Size: old.Size}
	if s.Offline {
		info.Availability = Offline
		return info
	}
	if v.System != "" && v.System != system {
		return OutputInfo{Availability: EvalFailed}
	}
	path := v.StorePath
	if path == "" && time.Since(old.Fetched) < 7*24*time.Hour {
		path = old.Path
	}
	if path == "" {
		budget := 12 * time.Second
		if focused {
			budget = 35 * time.Second
		}
		var sourcePath string
		if v.Source == catalog.History {
			fetch, cancel := context.WithTimeout(ctx, 60*time.Second)
			var err error
			sourcePath, err = s.Runner.historySource(fetch, v.Revision)
			timedOut := errors.Is(fetch.Err(), context.DeadlineExceeded)
			cancel()
			if err != nil {
				info.Availability = SourceFailed
				info.Detail = nixReason(err)
				if timedOut {
					info.Availability = SourceTimeout
					info.Detail = "fetching pinned nixpkgs timed out"
				}
				return info
			}
		}
		eval, cancel := context.WithTimeout(ctx, budget)
		var err error
		path, err = s.Runner.outputPathAt(eval, v, system, sourcePath)
		timedOut := errors.Is(eval.Err(), context.DeadlineExceeded)
		cancel()
		if err != nil {
			info.Availability = EvalFailed
			info.Detail = nixReason(err)
			if timedOut {
				info.Availability = LookupTimeout
				info.Detail = "Nix evaluation timed out"
			} else if strings.Contains(info.Detail, "because it has an unfree license") {
				info.Availability = UnfreeBlocked
			} else if strings.Contains(info.Detail, "marked as broken") {
				info.Availability = BrokenBlocked
			}
			return info
		}
	}
	if !catalog.ValidStorePath(path) {
		info.Availability = EvalFailed
		return info
	}
	local := make(chan localInfo, 1)
	go func() { local <- s.localOutput(ctx, path) }()
	size, status := s.narInfo(ctx, path)
	stored := <-local
	info.Availability = status
	if stored.availability == InStore {
		info.Availability = InStore
		if size.Installed == nil {
			size.Installed = stored.size
		}
	} else if status == NotInPublicCache && stored.availability != NotInPublicCache {
		info.Availability = stored.availability
	}
	if info.Availability == LookupTimeout {
		if status == LookupTimeout {
			info.Availability = CacheTimeout
			info.Detail = "public cache lookup timed out"
		} else {
			info.Availability = StoreTimeout
			info.Detail = "local store lookup timed out"
		}
	}
	if size.Installed != nil {
		info.Installed = size.Installed
	}
	if size.Download != nil {
		info.Download = size.Download
	}
	if ctx.Err() == nil && (path != old.Path || time.Since(old.Fetched) >= 7*24*time.Hour || !size.Empty()) {
		s.saveSize(key, info.Size, path)
	}
	return info
}

func (s *Sizes) saveSize(key string, size Size, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.records[key]; old.Path == path && time.Since(old.Fetched) < 7*24*time.Hour && sameBytes(old.Download, size.Download) && sameBytes(old.Installed, size.Installed) {
		return
	}
	s.records[key] = sizeRecord{Size: size, Fetched: time.Now(), Path: path}
	if s.CacheDir != "" && os.MkdirAll(s.CacheDir, 0700) == nil {
		if f, err := os.CreateTemp(s.CacheDir, ".sizes-*"); err == nil {
			werr := json.NewEncoder(f).Encode(s.records)
			cerr := f.Close()
			if werr == nil && cerr == nil {
				_ = os.Rename(f.Name(), s.cachePath())
			}
			_ = os.Remove(f.Name())
		}
	}
}

func nixReason(err error) string { return strings.TrimPrefix(err.Error(), "exit status 1: ") }

func sameBytes(a, b *uint64) bool { return a == b || (a != nil && b != nil && *a == *b) }

type localInfo struct {
	size         *uint64
	availability Availability
}

func (s *Sizes) localOutput(ctx context.Context, path string) localInfo {
	local, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	b, err := s.Runner.command(local, "path-info", "--offline", "--option", "substitute", "false", "--json", "--size", path).Output()
	if errors.Is(local.Err(), context.DeadlineExceeded) {
		return localInfo{availability: LookupTimeout}
	}
	// A missing output can be represented as null even on a nonzero exit.
	var rows map[string]*struct{ NarSize *uint64 }
	if json.Unmarshal(b, &rows) == nil {
		if row, checked := rows[path]; checked {
			if row == nil {
				return localInfo{availability: NotInPublicCache}
			}
			if err == nil {
				return localInfo{row.NarSize, InStore}
			}
		}
	}
	return localInfo{availability: CheckFailed}
}

func (s *Sizes) narInfo(ctx context.Context, path string) (Size, Availability) {
	digest := strings.TrimPrefix(path, "/nix/store/")[:32]
	req, err := http.NewRequestWithContext(ctx, "GET", "https://cache.nixos.org/"+digest+".narinfo", nil)
	if err != nil {
		return Size{}, CheckFailed
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return Size{}, lookupFailure(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return Size{}, NotInPublicCache
	}
	if resp.StatusCode != http.StatusOK {
		return Size{}, CheckFailed
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (128<<10)+1))
	if err != nil {
		return Size{}, lookupFailure(err)
	}
	if len(data) > 128<<10 {
		return Size{}, CheckFailed
	}
	size := parseNarInfo(strings.NewReader(string(data)), path)
	if size.Empty() {
		return size, CheckFailed
	}
	return size, PublicCache
}
func lookupFailure(err error) Availability {
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return LookupTimeout
	}
	return CheckFailed
}

func parseNarInfo(r io.Reader, path string) Size {
	var sz Size
	var storePath string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ": ")
		if !ok {
			continue
		}
		switch k {
		case "StorePath":
			storePath = v
		case "FileSize", "NarSize":
			if n, err := strconv.ParseUint(v, 10, 64); err == nil {
				if k == "FileSize" {
					sz.Download = &n
				} else {
					sz.Installed = &n
				}
			}
		}
	}
	if sc.Err() != nil || storePath != path {
		return Size{}
	}
	return sz
}
func shardKey(attr string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(attr) {
		if b.Len() == 2 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "_"
	}
	return b.String()
}

var systemPatternForSize = regexp.MustCompile(`^[a-z0-9_]+-[a-z0-9_]+$`)

// BuildIndex holds version-level evidence, not proof about a specific pin.
// A missing system is not evidence that the version can't be built there.
type BuildIndex struct {
	Sizes   map[string]Size
	Systems map[string][]string
}

// IndexedSystems are the systems currently published by Nixpkgs Multiverse.
func IndexedSystems() []string { return []string{"aarch64-darwin", "aarch64-linux", "x86_64-linux"} }

func (s *Sizes) Index(ctx context.Context, attr, host string) BuildIndex {
	out := BuildIndex{Sizes: map[string]Size{}, Systems: map[string][]string{}}
	systems := IndexedSystems()
	if host != "" && host != systems[0] && host != systems[1] && host != systems[2] {
		systems = append(systems, host)
	}
	rows := make([]map[string]shardRow, len(systems))
	var wg sync.WaitGroup
	for i, system := range systems {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows[i] = s.indexedRows(ctx, attr, system)
		}()
	}
	wg.Wait()
	for i, system := range systems {
		for ver, row := range rows[i] {
			if row.OK == 1 && row.Digest != "" {
				out.Systems[ver] = append(out.Systems[ver], system)
			}
			if system == host {
				if sz := (Size{row.Download, row.Installed}); !sz.Empty() {
					out.Sizes[ver] = sz
				}
			}
		}
	}
	return out
}

func (s *Sizes) indexedRows(ctx context.Context, attr, system string) map[string]shardRow {
	if s.Offline || !systemPatternForSize.MatchString(system) {
		return nil
	}
	key := system + "/" + shardKey(attr)
	for {
		s.mu.Lock()
		if r, ok := s.shards[key]; ok && time.Since(r.fetched) < time.Hour {
			s.mu.Unlock()
			return r.Attrs[attr]
		}
		if f, ok := s.flights[key]; ok {
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil
			case <-f.done:
				continue
			}
		}
		f := shardFlight{make(chan struct{})}
		s.flights[key] = f
		s.mu.Unlock()
		sh, ok := s.fetchShard(ctx, key)
		s.mu.Lock()
		if ok {
			if len(s.shards) >= 64 {
				for k := range s.shards {
					delete(s.shards, k)
					break
				}
			}
			s.shards[key] = shardRecord{sh, time.Now()}
		}
		delete(s.flights, key)
		close(f.done)
		s.mu.Unlock()
		if !ok {
			return nil
		}
	}
}
func (s *Sizes) fetchShard(ctx context.Context, key string) (sh shard, ok bool) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://nixmultiverse.com/meta-"+key+".json", nil)
	if err != nil {
		return sh, false
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return sh, false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return sh, true
	}
	if resp.StatusCode != http.StatusOK {
		return sh, false
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&sh)
	return sh, err == nil
}
