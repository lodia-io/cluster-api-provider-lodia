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

	"golang.org/x/mod/module"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

func TestTheDocsNameTheAnnotationAndTheReasonUsersActOn(t *testing.T) {
	for _, doc := range []string{
		filepath.Join("docs", "move.md"),
		filepath.Join("docs", "decisions", "hosted-control-planes-do-not-move.md"),
	} {
		raw, err := os.ReadFile(filepath.Join("..", "..", doc))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{v1alpha1.UIDAnnotation, v1alpha1.CopyOfAnotherObjectReason} {
			if !strings.Contains(string(raw), "`"+name+"`") {
				t.Errorf("%s does not name `%s`", doc, name)
			}
		}
	}
}

func TestTheDocsNameNoOtherNameOfTheGroupThanTheAPIDefines(t *testing.T) {
	defined := []string{v1alpha1.UIDAnnotation, v1alpha1.Finalizer, v1alpha1.GroupVersion.String()}
	names := regexp.MustCompile(regexp.QuoteMeta(v1alpha1.GroupVersion.Group) + "/[a-z0-9-]*[a-z0-9]")
	root := filepath.Join("..", "..")
	listed := exec.CommandContext(t.Context(), "git", "ls-files", "-z", "*.md")
	listed.Dir = root
	out, err := listed.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	docs := strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 })
	for _, required := range []string{
		"CLAUDE.md",
		"docs/move.md",
		"docs/decisions/hosted-control-planes-do-not-move.md",
		"test/e2e/README.md",
		".claude/rules/e2e.md",
	} {
		if !slices.Contains(docs, required) {
			t.Fatalf("git ls-files lists %d Markdown files, and not %s: want every tracked one, nested and hidden directories included", len(docs), required)
		}
	}
	for _, doc := range docs {
		raw, err := os.ReadFile(filepath.Join(root, doc))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names.FindAllString(string(raw), -1) {
			if !slices.Contains(defined, name) {
				t.Errorf("%s names `%s`, which the API does not define", doc, name)
			}
		}
	}
}

func TestTheInstallPageTakesTheChartOfTheLodiaThatMainIsBuiltOn(t *testing.T) {
	root := filepath.Join("..", "..")
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	pin := lodiaPin.FindSubmatch(gomod)
	if pin == nil {
		t.Fatalf("go.mod does not name Lodia as %s", lodiaPin)
	}
	version := string(pin[1])
	chart := "oci://ghcr.io/lodia-io/charts/lodia \\\n  --version " + strings.TrimPrefix(version, "v") + " "
	if module.IsPseudoVersion(version) {
		at, err := module.PseudoVersionTime(version)
		if err != nil {
			t.Fatal(err)
		}
		rev, err := module.PseudoVersionRev(version)
		if err != nil {
			t.Fatal(err)
		}
		chart = "oci://ghcr.io/lodia-io/charts-dev/lodia \\\n  --version " + strings.TrimPrefix(module.PseudoVersion("v0", "", at, rev), "v") + " "
	}

	page, err := os.ReadFile(filepath.Join(root, "docs", "install.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), chart) {
		t.Errorf("docs/install.md does not install %q, the chart of %s that go.mod pins", chart, version)
	}
}
