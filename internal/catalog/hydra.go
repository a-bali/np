package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var storePathPattern = regexp.MustCompile(`^/nix/store/[0123456789abcdfghijklmnpqrsvwxyz]{32}-[a-zA-Z0-9+._?=-]+$`)

func ValidStorePath(path string) bool { return storePathPattern.MatchString(path) }

// RecentBuilds supplements the channel history with successful builds of the
// selected job. Hydra does not expose a bulk per-attribute version catalog.
func (l *Loader) RecentBuilds(ctx context.Context, attr, system string) []Version {
	return recentBuilds(ctx, l.Client, "https://hydra.nixos.org", attr, system)
}
func recentBuilds(ctx context.Context, client *http.Client, base, attr, system string) []Version {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	get := func(path string, dst any) bool {
		req, err := http.NewRequestWithContext(ctx, "GET", base+path, nil)
		if err != nil {
			return false
		}
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(dst) == nil
	}
	type build struct {
		ID                   int
		System, Job, NixName string
		Timestamp            int64
		Status               *int                             `json:"buildstatus"`
		Evals                []int                            `json:"jobsetevals"`
		Outputs              map[string]struct{ Path string } `json:"buildoutputs"`
	}
	job := attr + "." + system
	query := url.Values{"nr": {"12"}, "project": {"nixpkgs"}, "jobset": {"unstable"}, "job": {job}}
	var list []build
	if !get("/api/latestbuilds?"+query.Encode(), &list) {
		return nil
	}
	seen := map[[2]string]bool{}
	var out []Version
	attempts := 0
	for _, b := range list {
		if b.ID <= 0 || b.Status == nil || *b.Status != 0 || b.Job != job || b.System != system {
			continue
		}
		_, version := parseDrvName(b.NixName)
		if version == "" {
			continue
		}
		if attempts >= 3 {
			break
		}
		attempts++
		var full build
		if !get("/build/"+strconv.Itoa(b.ID), &full) || full.ID != b.ID || full.Job != job || full.System != system || full.NixName != b.NixName || full.Status == nil || *full.Status != 0 || len(full.Evals) == 0 {
			continue
		}
		path := full.Outputs["out"].Path
		if !ValidStorePath(path) {
			continue
		}
		// The first evaluation gives the commit which originally scheduled the job.
		id := full.Evals[0]
		if id <= 0 {
			continue
		}
		var eval struct {
			ID        int
			Timestamp int64
			Inputs    map[string]struct{ URI, Revision string } `json:"jobsetevalinputs"`
		}
		if !get(fmt.Sprintf("/eval/%d", id), &eval) || eval.ID != id {
			continue
		}
		input := eval.Inputs["nixpkgs"]
		uri := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(input.URI), "/"), ".git")
		if uri != "https://github.com/nixos/nixpkgs" || !ValidCommit(input.Revision) {
			continue
		}
		key := [2]string{version, input.Revision}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Version{Attr: attr, Value: version, Source: Hydra, Revision: Revision{Commit: input.Revision, Date: time.Unix(eval.Timestamp, 0).UTC().Format("2006-01-02")}, StorePath: path, System: system})
	}
	SortVersions(out)
	return out
}

// Match builtins.parseDrvName: the version starts after the first hyphen
// followed by something other than an ASCII letter.
func parseDrvName(name string) (string, string) {
	for i := 0; i+1 < len(name); i++ {
		if name[i] != '-' {
			continue
		}
		c := name[i+1]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return name[:i], name[i+1:]
		}
	}
	return name, ""
}
