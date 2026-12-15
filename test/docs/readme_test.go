// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package docs_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var fenced = regexp.MustCompile("(?ms)^```[a-z]*\n.*?\n```$")

func TestTheReadmeInstallsAsTheDocsDo(t *testing.T) {
	root := filepath.Join("..", "..")
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	docs, err := os.ReadFile(filepath.Join(root, "docs", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, install, _ := strings.Cut(string(readme), "\n## Install\n")
	install, _, _ = strings.Cut(install, "\n## ")
	blocks := fenced.FindAllString(install, -1)
	if len(blocks) != 2 {
		t.Fatalf("README.md has %d blocks under Install, want clusterctl's entry and its command", len(blocks))
	}
	_, home, _ := strings.Cut(string(docs), "\n### With clusterctl\n")
	home, _, _ = strings.Cut(home, "\n### ")
	for _, block := range blocks {
		if !strings.Contains(home, block) {
			t.Errorf("README.md installs with a block that docs/README.md does not have under With clusterctl:\n%s", block)
		}
	}
}
