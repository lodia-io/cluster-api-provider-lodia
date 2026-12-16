// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package docs_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const maxComment = 80

var (
	source    = regexp.MustCompile(`^// https?://\S+$`)
	directive = regexp.MustCompile(`^//(go:|nolint|\s*\+|\s*@todo|\s*Copyright |\s*SPDX-)`)
	stop      = regexp.MustCompile(`[.!?]\s+`)
	ended     = regexp.MustCompile(`[.!?:]["')]*$`)
	apart     = regexp.MustCompile(`^//(\s*$|\t|   | - | \d+\. )`)
)

func TestACommentIsShortEnoughToRead(t *testing.T) {
	for at, group := range commentsOfTheCode(t) {
		words := 0
		for _, n := range wordsOf(group) {
			words += n
			if n > maxSentence {
				t.Errorf("%s: a sentence of %d words, at most %d: %s", at, n, maxSentence, prose(group))
			}
		}
		if words > maxComment {
			t.Errorf("%s: a comment of %d words, at most %d: say what the code does not, at the line that it is about", at, words, maxComment)
		}
	}
}

func TestACommentBreaksOnlyBetweenSentences(t *testing.T) {
	for at, group := range commentsOfTheCode(t) {
		if line := broken(group); line != "" {
			t.Errorf("%s: %q ends inside a sentence: a sentence stands on one line", at, line)
		}
	}
}

func commentsOfTheCode(t *testing.T) map[string]*ast.CommentGroup {
	t.Helper()
	root := filepath.Join("..", "..")
	listed := exec.CommandContext(t.Context(), "git", "ls-files", "-z", "*.go")
	listed.Dir = root
	files, err := listed.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	out := map[string]*ast.CommentGroup{}
	for _, name := range strings.FieldsFunc(string(files), func(r rune) bool { return r == 0 }) {
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, filepath.Join(root, name), nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if ast.IsGenerated(parsed) {
			continue
		}
		for _, group := range parsed.Comments {
			out[fmt.Sprintf("%s:%d", name, fset.Position(group.Pos()).Line)] = group
		}
	}
	if len(out) == 0 {
		t.Fatal("the code has no comment")
	}
	return out
}

func prose(group *ast.CommentGroup) string {
	var out []string
	for _, c := range group.List {
		switch {
		case directive.MatchString(c.Text):
		case source.MatchString(c.Text) || strings.HasPrefix(c.Text, "//\t"):
			out = append(out, ".")
		default:
			out = append(out, strings.TrimSpace(strings.Trim(c.Text, "/*")))
		}
	}
	return strings.Join(out, " ")
}

func wordsOf(group *ast.CommentGroup) []int {
	var out []int
	for _, s := range stop.Split(prose(group), -1) {
		if n := count(s); n > 0 {
			out = append(out, n)
		}
	}
	return out
}

func broken(group *ast.CommentGroup) string {
	for i, c := range group.List[:len(group.List)-1] {
		next := group.List[i+1].Text
		if source.MatchString(c.Text) || ended.MatchString(c.Text) {
			continue
		}
		if !slices.ContainsFunc([]string{c.Text, next}, func(l string) bool { return directive.MatchString(l) || apart.MatchString(l) }) {
			return c.Text
		}
	}
	return ""
}

func TestACommentIsReadAsAPersonReadsIt(t *testing.T) {
	for _, c := range []struct {
		name, comment string
		words         []int
		broken        string
	}{
		{"one sentence", "// One two three.\n", []int{3}, ""},
		{"a sentence over two lines", "// One two\n// three.\n", []int{3}, "// One two"},
		{"two sentences on a line", "// One two. etcd three.\n// Four.\n", []int{2, 2, 1}, ""},
		{"links under a sentence", "// One two:\n// https://example.com/a/b#L1-L2\n// https://example.com/c\n// Three.\n", []int{2, 1}, ""},
		{"a sentence that a link cuts", "// One two\n// https://example.com/a\n// three.\n", []int{2, 1}, "// One two"},
		{"a block under a sentence", "// One two:\n//\n//\tthree four\n//\n// five six.\n", []int{2, 2}, ""},
		{"a marker", "// One\n// +optional\n", []int{1}, ""},
		{"a @todo", "// One.\n// @todo: two three (todo.md).\n", []int{1}, ""},
		{"a list", "// One:\n//   - two\n//   - three\n", []int{3}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			parsed, err := parser.ParseFile(token.NewFileSet(), "a.go", c.comment+"package a\n", parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			group := parsed.Comments[0]
			if got := wordsOf(group); !slices.Equal(got, c.words) {
				t.Errorf("sentences of %v words, want %v: %q", got, c.words, prose(group))
			}
			if got := broken(group); got != c.broken {
				t.Errorf("broken at %q, want %q", got, c.broken)
			}
		})
	}
}
