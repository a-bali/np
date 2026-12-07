package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/andybalholm/brotli"
	"golang.org/x/net/html"
)

const optionLimit = 64 << 20

func (l *Loader) loadOptions(ctx context.Context, source Source) (*Snapshot, error) {
	var channel string
	uri := "https://nix-community.github.io/home-manager/print.html"
	if source != HomeManager {
		channel = "nixos-unstable"
		if source == NixOSStable {
			var err error
			channel, err = l.stable(ctx)
			if err != nil {
				return nil, err
			}
		}
		uri = l.channels + "/" + channel + "/options.json.br"
	}
	resp, err := l.get(ctx, uri)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var opts []Option
	if source != HomeManager {
		opts, err = parseNixOSOptions(brotli.NewReader(io.LimitReader(resp.Body, optionLimit)), source)
	} else {
		opts, err = parseHomeOptions(io.LimitReader(resp.Body, optionLimit))
	}
	if err != nil {
		return nil, err
	}
	if len(opts) == 0 {
		return nil, errors.New("empty options catalog")
	}
	return &Snapshot{Source: source, Channel: channel, Options: opts}, nil
}

func parseNixOSOptions(r io.Reader, source Source) ([]Option, error) {
	var raw map[string]struct{ Description, Default, Example json.RawMessage }
	if err := json.NewDecoder(io.LimitReader(r, optionLimit)).Decode(&raw); err != nil {
		return nil, err
	}
	opts := make([]Option, 0, len(raw))
	for name, x := range raw {
		opts = append(opts, Option{name, source, optionValue(x.Description), optionValue(x.Default), optionValue(x.Example)})
	}
	return opts, nil
}
func optionValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if raw[0] == '"' && json.Unmarshal(raw, &s) == nil {
		return s
	}
	var expr struct {
		Type string `json:"_type"`
		Text string
	}
	if raw[0] == '{' && json.Unmarshal(raw, &expr) == nil && strings.HasPrefix(expr.Type, "literal") {
		return expr.Text
	}
	return string(raw)
}

func parseHomeOptions(r io.Reader) ([]Option, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return nil, err
	}
	var opts []Option
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "h2" {
			for _, a := range n.Attr {
				if a.Key != "id" || !strings.HasPrefix(a.Val, "opt-") {
					continue
				}
				name := strings.NewReplacer("“", `"`, "”", `"`).Replace(strings.TrimSpace(htmlText(n, nil)))
				if strings.Contains(a.Val, "__") || name == "" {
					name = strings.TrimPrefix(a.Val, "opt-")
				}
				o := Option{Name: name, Source: HomeManager}
				var desc []string
				prop := ""
				for x := n.NextSibling; x != nil; x = x.NextSibling {
					if x.Type != html.ElementNode {
						continue
					}
					if x.Data == "h1" || x.Data == "h2" || x.Data == "nav" {
						break
					}
					var label *html.Node
					if x.Data == "p" {
						for c := x.FirstChild; c != nil; c = c.NextSibling {
							if c.Type == html.TextNode && strings.TrimSpace(c.Data) == "" {
								continue
							}
							if c.Type == html.ElementNode && c.Data == "em" {
								label = c
							}
							break
						}
					}
					val := strings.TrimSpace(htmlText(x, label))
					if label != nil {
						switch strings.TrimSpace(htmlText(label, nil)) {
						case "Type:", "Default:", "Example:", "Declared by:":
							prop = strings.TrimSpace(htmlText(label, nil))
							if val == "" {
								continue
							}
						default:
							val = strings.TrimSpace(htmlText(x, nil))
						}
					}
					switch prop {
					case "Default:":
						o.Default = val
						prop = "skip"
					case "Example:":
						o.Example = val
						prop = "skip"
					case "":
						if val != "" {
							desc = append(desc, val)
						}
					}
				}
				o.Description = strings.Join(desc, "\n\n")
				opts = append(opts, o)
				break
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return opts, nil
}
func htmlText(n, skip *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x == skip {
			return
		}
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
			return
		}
		if x.Data == "br" {
			b.WriteByte('\n')
			return
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if x.Data == "p" || x.Data == "li" || x.Data == "pre" {
			b.WriteByte('\n')
		}
	}
	walk(n)
	return b.String()
}
