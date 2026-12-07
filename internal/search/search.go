package search

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"np/internal/catalog"
)

type Index struct {
	Packages []catalog.Package
	docs     []document
}
type document struct{ names, descriptions, text, originalNames, originalDescriptions []string }

func New(packages []catalog.Package) *Index {
	slices.SortFunc(packages, func(a, b catalog.Package) int {
		return cmp.Or(cmp.Compare(a.Attr, b.Attr), cmp.Compare(a.Key(), b.Key()))
	})
	index := &Index{Packages: packages, docs: make([]document, len(packages))}
	for i, p := range packages {
		d := &index.docs[i]
		d.originalNames = []string{p.Attr}
		for _, o := range p.Options {
			if o.Description != "" && !slices.Contains(d.originalDescriptions, o.Description) {
				d.originalDescriptions = append(d.originalDescriptions, o.Description)
				d.text = append(d.text, strings.ToLower(strings.SplitN(o.Description, "\n", 2)[0]))
			}
		}
		for _, c := range []*catalog.Current{p.Unstable, p.Stable, p.Latest} {
			if c == nil {
				continue
			}
			for _, name := range []string{c.Pname, c.Name} {
				if name != "" && !slices.Contains(d.originalNames, name) {
					d.originalNames = append(d.originalNames, name)
				}
			}
			for _, desc := range []string{c.Meta.Description, c.Meta.LongDescription} {
				if desc != "" && !slices.Contains(d.originalDescriptions, desc) {
					d.originalDescriptions = append(d.originalDescriptions, desc)
				}
			}
		}
		for _, n := range d.originalNames {
			d.names = append(d.names, strings.ToLower(n))
		}
		for _, desc := range d.originalDescriptions {
			d.descriptions = append(d.descriptions, strings.ToLower(desc))
		}
		// Avoid treating an entire paragraph as a subsequence. Multi-word queries can
		// still match words in different descriptions or in both a name and a description.
		for _, c := range []*catalog.Current{p.Unstable, p.Stable, p.Latest} {
			if c != nil && c.Meta.Description != "" {
				d.text = append(d.text, strings.ToLower(c.Meta.Description))
			}
		}
	}
	return index
}

type rank struct{ tier, cost int }

func compare(a, b rank) int {
	if c := cmp.Compare(a.tier, b.tier); c != 0 {
		return c
	}
	return cmp.Compare(a.cost, b.cost)
}

var noMatch = rank{tier: 100}

func (i *Index) Find(ctx context.Context, query string) ([]int, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		out := make([]int, len(i.Packages))
		for j := range out {
			out[j] = j
		}
		return out, nil
	}
	// Plain text is already covered by fuzzy search. Regex syntax augments
	// the same results; an unfinished pattern can still match literally.
	var re *regexp.Regexp
	if regexp.QuoteMeta(query) != query {
		re, _ = regexp.Compile(query)
	}
	query = strings.ToLower(query)
	tokens := strings.Fields(query)
	type match struct {
		idx  int
		rank rank
	}
	matches := make([]match, 0, 64)
	for j, d := range i.docs {
		if j%256 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		r := fuzzyRank(d, query, tokens)
		if re != nil {
			if alt := regexRank(d, re); compare(alt, r) < 0 {
				r = alt
			}
		}
		if r != noMatch {
			matches = append(matches, match{j, r})
		}
	}
	slices.SortFunc(matches, func(a, b match) int {
		if c := compare(a.rank, b.rank); c != 0 {
			return c
		}
		return cmp.Compare(a.idx, b.idx)
	})
	out := make([]int, len(matches))
	for j, m := range matches {
		out[j] = m.idx
	}
	return out, nil
}
func regexRank(d document, re *regexp.Regexp) rank {
	best := noMatch
	for i, name := range d.originalNames {
		if r := re.FindStringIndex(name); r != nil {
			score := rank{2, r[0]*4 + len(name) - (r[1] - r[0])}
			if r[0] == 0 && r[1] == len(name) {
				// An actual exact name outranks a regex that happens to span it.
				score = rank{0, 2 + min(1, i)}
			} else if r[0] == 0 {
				score.tier = 1
			}
			if compare(score, best) < 0 {
				best = score
			}
		}
	}
	if best != noMatch {
		return best
	}
	for _, desc := range d.originalDescriptions {
		if re.MatchString(desc) {
			return rank{4, 0}
		}
	}
	return best
}
func fuzzyRank(d document, q string, tokens []string) rank {
	if len(tokens) == 1 {
		return tokenRank(d, q)
	}
	// Prefer a whole name/description phrase to a scattered match in the same tier.
	whole := noMatch
	for i, n := range d.names {
		if r := nameRank(n, q, i); compare(r, whole) < 0 {
			whole = r
		}
	}
	var spread rank
	for _, t := range tokens {
		r := tokenRank(d, t)
		if r == noMatch {
			return whole
		}
		spread.tier = max(spread.tier, r.tier)
		spread.cost += r.cost + 1
	}
	for _, desc := range d.descriptions {
		if strings.Contains(desc, q) && compare(rank{4, 0}, whole) < 0 {
			whole = rank{4, 0}
			break
		}
	}
	if compare(whole, spread) <= 0 {
		return whole
	}
	return spread
}
func tokenRank(d document, q string) rank {
	best := noMatch
	for i, n := range d.names {
		if r := nameRank(n, q, i); compare(r, best) < 0 {
			best = r
		}
	}
	if best != noMatch {
		return best
	}
	for _, desc := range d.descriptions {
		if strings.Contains(desc, q) {
			return rank{4, 0}
		}
	}
	if len(q) > 1 {
		for _, desc := range d.text {
			for word := range strings.FieldsFuncSeq(desc, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
				if n, ok := subseq(word, q); ok {
					r := rank{5, n}
					if compare(r, best) < 0 {
						best = r
					}
				}
			}
		}
	}
	return best
}
func nameRank(name, q string, field int) rank {
	if name == q {
		return rank{0, min(1, field)}
	}
	if at := strings.Index(name, q); at >= 0 {
		if at == 0 {
			return rank{1, len(name) - len(q)}
		}
		return rank{2, at*4 + len(name) - len(q)}
	}
	if n, ok := subseq(name, q); ok {
		return rank{3, n}
	}
	return noMatch
}
func subseq(s, q string) (int, bool) {
	start, at := 0, 0
	for j, r := range q {
		k := strings.IndexRune(s[at:], r)
		if k < 0 {
			return 0, false
		}
		if j == 0 {
			start = k
		}
		at += k + len(string(r))
	}
	// Prefer fewer gaps, then matches nearer the beginning.
	return (at-start-len(q))*8 + start*2 + len(s) - len(q), true
}
