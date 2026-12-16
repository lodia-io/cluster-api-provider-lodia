// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package docs_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	target    = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	heading   = regexp.MustCompile(`(?m)^#{1,6} +(.+?) *$`)
	lodiaLink = regexp.MustCompile(`github\.com/lodia-io/lodia/(?:blob|tree|releases/tag)/([^/)\s]+)([^)\s]*)`)
	lodiaPin  = regexp.MustCompile(`(?m)^\s*go\.lodia\.io/lodia/api (\S+)$`)
	lodiaSHA  = regexp.MustCompile(`(?m)^LODIA_COMMIT \S?= (\S+)$`)
	blocks    = regexp.MustCompile("(?ms)^ *```.*?\n *```$")
	notInSlug = regexp.MustCompile(`[^\p{L}\p{N} _-]`)
)

func TestEveryRelativeLinkLeadsSomewhere(t *testing.T) {
	root := filepath.Join("..", "..")
	for name, page := range markdown(t) {
		for _, m := range target.FindAllStringSubmatch(blocks.ReplaceAllString(page, ""), -1) {
			if strings.Contains(m[1], "://") || strings.HasPrefix(m[1], "mailto:") {
				continue
			}
			file, anchor, _ := strings.Cut(m[1], "#")
			linked := filepath.Join(root, name)
			if file != "" {
				linked = filepath.Join(root, filepath.Dir(name), file)
			}
			if _, err := os.Stat(linked); err != nil {
				t.Errorf("%s links to %s, which is not there", name, m[1])
				continue
			}
			if anchor == "" || filepath.Ext(linked) != ".md" {
				continue
			}
			raw, err := os.ReadFile(linked)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(anchors(string(raw)), anchor) {
				t.Errorf("%s links to %s, and there is no such heading", name, m[1])
			}
		}
	}
}

func TestEveryLinkIntoLodiaNamesTheLodiaThatThisOneIsBuiltOn(t *testing.T) {
	var refs []string
	for file, pin := range map[string]*regexp.Regexp{"go.mod": lodiaPin, "Makefile": lodiaSHA} {
		raw, err := os.ReadFile(filepath.Join("..", "..", file))
		if err != nil {
			t.Fatal(err)
		}
		m := pin.FindSubmatch(raw)
		if m == nil {
			t.Fatalf("%s does not name Lodia as %s", file, pin)
		}
		refs = append(refs, string(m[1]))
	}
	found := 0
	for name, page := range markdown(t) {
		for _, m := range lodiaLink.FindAllStringSubmatch(page, -1) {
			found++
			if !slices.Contains(refs, m[1]) {
				t.Errorf("%s links to Lodia at %s, want one of %q: %s", name, m[1], refs, m[0])
			}
			if strings.Contains(m[2], "#L") {
				t.Errorf("%s links to a line of Lodia, which the next release moves: %s", name, m[0])
			}
		}
	}
	if found == 0 {
		t.Error("no page links into Lodia")
	}
}

func markdown(t *testing.T) map[string]string {
	t.Helper()
	root := filepath.Join("..", "..")
	listed := exec.CommandContext(t.Context(), "git", "ls-files", "-z", "*.md")
	listed.Dir = root
	names, err := listed.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	out := map[string]string{}
	for name := range strings.SplitSeq(strings.TrimSuffix(string(names), "\x00"), "\x00") {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		out[name] = string(raw)
	}
	return out
}

// anchors are the headings as GitHub names them in links.
func anchors(page string) []string {
	var out []string
	for _, m := range heading.FindAllStringSubmatch(blocks.ReplaceAllString(page, ""), -1) {
		text := strings.ToLower(link.ReplaceAllString(m[1], "$1"))
		out = append(out, strings.ReplaceAll(notInSlug.ReplaceAllString(text, ""), " ", "-"))
	}
	return out
}

func TestAnAnchorIsWhatGitHubMakesOfAHeading(t *testing.T) {
	page := "# The contract\n\n## What `Ready` says, and why\n\n### See [the guide](a.md) v1.2\n\n```sh\n# not a heading\n```\n"
	want := []string{"the-contract", "what-ready-says-and-why", "see-the-guide-v12"}
	if got := anchors(page); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
