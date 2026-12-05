// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package build_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

const (
	lodiaAPI      = "go.lodia.io/lodia/api"
	clusterAPIAPI = "sigs.k8s.io/cluster-api/api"
)

var (
	lodiaCommit = regexp.MustCompile(`(?m)^LODIA_COMMIT\s*[:?]?=\s*(\S+)\s*$`)
	fullCommit  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type originOf func(path, version string) (string, error)

func requiredVersion(name string, gomod []byte, path string) (string, error) {
	file, err := modfile.Parse(name, gomod, nil)
	if err != nil {
		return "", err
	}
	for _, require := range file.Require {
		if require.Mod.Path == path {
			return require.Mod.Version, nil
		}
	}
	return "", fmt.Errorf("%s requires no %s", name, path)
}

func refuseReplaces(name string, gomod []byte) error {
	file, err := modfile.Parse(name, gomod, nil)
	if err != nil {
		return err
	}
	pinned := []string{lodiaAPI, clusterAPIAPI, "sigs.k8s.io/cluster-api"}
	var replaced []string
	for _, replace := range file.Replace {
		if slices.Contains(pinned, replace.Old.Path) {
			replaced = append(replaced, replace.Old.Path)
		}
	}
	if len(replaced) > 0 {
		return fmt.Errorf("%s replaces %s, which the pins of both go.mod files must name", name, strings.Join(replaced, ", "))
	}
	return nil
}

func pinnedRevision(version string, origin originOf) (string, error) {
	if module.IsPseudoVersion(version) {
		return module.PseudoVersionRev(version)
	}
	hash, err := origin(lodiaAPI, version)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", lodiaAPI, version, err)
	}
	if !fullCommit.MatchString(hash) {
		return "", fmt.Errorf("%s %s: its origin names no full commit, but %q", lodiaAPI, version, hash)
	}
	return hash, nil
}

func lodiaPin(gomod, makefile []byte, origin originOf) error {
	if err := refuseReplaces("go.mod", gomod); err != nil {
		return err
	}
	version, err := requiredVersion("go.mod", gomod, lodiaAPI)
	if err != nil {
		return err
	}
	rev, err := pinnedRevision(version, origin)
	if err != nil {
		return err
	}
	found := lodiaCommit.FindSubmatch(makefile)
	if found == nil {
		return errors.New("the Makefile sets no LODIA_COMMIT")
	}
	if commit := string(found[1]); len(commit) != 40 || !strings.HasPrefix(commit, rev) {
		return fmt.Errorf("LODIA_COMMIT %q is not the full commit that go.mod pins, %s", commit, rev)
	}
	return nil
}

func apiPins(gomod, apiGomod []byte) error {
	if err := refuseReplaces("go.mod", gomod); err != nil {
		return err
	}
	if err := refuseReplaces("api/go.mod", apiGomod); err != nil {
		return err
	}
	var differing []string
	for _, path := range []string{lodiaAPI, clusterAPIAPI} {
		want, err := requiredVersion("go.mod", gomod, path)
		if err != nil {
			return err
		}
		got, err := requiredVersion("api/go.mod", apiGomod, path)
		if err != nil {
			return err
		}
		if got != want {
			differing = append(differing, fmt.Sprintf("%s is %s in api/go.mod and %s in go.mod", path, got, want))
		}
	}
	if len(differing) > 0 {
		return fmt.Errorf("the API module pins what the main module does not: %s", strings.Join(differing, "; "))
	}
	return nil
}

func downloadedOrigin(path, version string) (hash string, err error) {
	dir, err := os.MkdirTemp("", "origin")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	cmd := exec.Command("go", "mod", "download", "-json", path+"@"+version)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
	out, runErr := cmd.Output()
	var downloaded struct {
		Error  string
		Origin struct{ Hash string }
	}
	parseErr := json.Unmarshal(out, &downloaded)
	switch {
	case downloaded.Error != "":
		return "", errors.New(downloaded.Error)
	case runErr != nil:
		if failed, ok := errors.AsType[*exec.ExitError](runErr); ok {
			runErr = fmt.Errorf("%w: %s", runErr, strings.TrimSpace(string(failed.Stderr)))
		}
		return "", runErr
	case parseErr != nil:
		return "", parseErr
	}
	return downloaded.Origin.Hash, nil
}

func TestLodiaCommitIsThePinnedAPI(t *testing.T) {
	gomod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	makefile, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	if err := lodiaPin(gomod, makefile, downloadedOrigin); err != nil {
		t.Fatal(err)
	}
}

func TestAWrongLodiaPinIsRefused(t *testing.T) {
	const (
		pinned     = "require go.lodia.io/lodia/api v0.0.0-20261114202616-f91168b1248d\n"
		released   = "require go.lodia.io/lodia/api v0.1.0-alpha.2\n"
		pinnedHash = "f91168b1248dc18151a0c2d442fe2050593a0866"
		taggedHash = "a4904b322877df319be14321fca6efb0f32c97c3"
	)
	named := func(hash string) originOf {
		return func(path, version string) (string, error) {
			if path != lodiaAPI || version != "v0.1.0-alpha.2" {
				return "", fmt.Errorf("asked for %s %s", path, version)
			}
			return hash, nil
		}
	}
	failing := func(path, version string) (string, error) {
		return "", errors.New("the network is down")
	}
	cases := []struct {
		name, gomod, makefile, want string
		origin                      originOf
	}{
		{"no requirement", "module m\n", "LODIA_COMMIT = " + pinnedHash + "\n", "requires no", nil},
		{"no commit", "module m\n" + pinned, "E2E_DIR = x\n", "sets no LODIA_COMMIT", nil},
		{"another commit", "module m\n" + pinned, "LODIA_COMMIT = f91168baaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n", "not the full commit", nil},
		{"a short commit", "module m\n" + pinned, "LODIA_COMMIT = f91168b1248d\n", "not the full commit", nil},
		{"a replace of Lodia", "module m\n" + pinned + "replace go.lodia.io/lodia/api => go.lodia.io/lodia/api v0.0.0-20261112004109-bf2882642645\n", "LODIA_COMMIT = " + pinnedHash + "\n", "go.mod replaces go.lodia.io/lodia/api", nil},
		{"a replace of the API module", "module m\n" + pinned + "replace go.lodia.io/cluster-api-provider-lodia/api => ./api\n", "LODIA_COMMIT = " + pinnedHash + "\n", "", nil},
		{"the pinned commit", "module m\n" + pinned, "LODIA_COMMIT = " + pinnedHash + "\n", "", nil},
		{"a release at its tag's commit", "module m\n" + released, "LODIA_COMMIT = " + taggedHash + "\n", "", named(taggedHash)},
		{"a release at another commit", "module m\n" + released, "LODIA_COMMIT = " + pinnedHash + "\n", "not the full commit that go.mod pins, " + taggedHash, named(taggedHash)},
		{"a release at a short commit", "module m\n" + released, "LODIA_COMMIT = " + taggedHash[:12] + "\n", "not the full commit", named(taggedHash)},
		{"a release at a commit that shares its tag's first 12 characters", "module m\n" + released, "LODIA_COMMIT = " + taggedHash[:12] + strings.Repeat("a", 28) + "\n", "not the full commit that go.mod pins", named(taggedHash)},
		{"a release whose origin names no commit", "module m\n" + released, "LODIA_COMMIT = " + taggedHash + "\n", "names no full commit", named("")},
		{"a release whose origin names a short commit", "module m\n" + released, "LODIA_COMMIT = " + taggedHash[:12] + "\n", "names no full commit", named(taggedHash[:12])},
		{"a release that cannot be downloaded", "module m\n" + released, "LODIA_COMMIT = " + taggedHash + "\n", "the network is down", failing},
		{"a release with no commit in the Makefile", "module m\n" + released, "E2E_DIR = x\n", "sets no LODIA_COMMIT", named(taggedHash)},
		{"a replace of a release", "module m\n" + released + "replace go.lodia.io/lodia/api => ../lodia/api\n", "LODIA_COMMIT = " + taggedHash + "\n", "go.mod replaces go.lodia.io/lodia/api", named(taggedHash)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			origin := c.origin
			if origin == nil {
				origin = func(path, version string) (string, error) {
					t.Fatalf("a pseudo-version asked the origin of %s %s", path, version)
					return "", nil
				}
			}
			err := lodiaPin([]byte(c.gomod), []byte(c.makefile), origin)
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("want accepted, got %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("want an error with %q, got %v", c.want, err)
			}
		})
	}
}

func TestAReleaseOfLodiasAPIIsPinnedByTheCommitOfItsTag(t *testing.T) {
	const (
		gomod    = "module m\nrequire go.lodia.io/lodia/api v0.1.0-alpha.1\n"
		tagged   = "ec154e905b519b44d49b539b5262f19beb15e179"
		makefile = "LODIA_COMMIT = " + tagged + "\n"
	)
	if err := lodiaPin([]byte(gomod), []byte(makefile), downloadedOrigin); err != nil {
		t.Errorf("v0.1.0-alpha.1 at its tag's commit: %v", err)
	}
	err := lodiaPin([]byte(gomod), []byte("LODIA_COMMIT = f91168b1248dc18151a0c2d442fe2050593a0866\n"), downloadedOrigin)
	if err == nil || !strings.Contains(err.Error(), "not the full commit that go.mod pins, "+tagged) {
		t.Errorf("v0.1.0-alpha.1 at another commit: %v", err)
	}
}

func TestADownloadThatFailsIsReportedWithWhatGoAnswers(t *testing.T) {
	cases := []struct{ name, env, value, want string }{
		{"a proxy that is off", "GOPROXY", "off", "module lookup disabled by GOPROXY=off"},
		{"modules that are off", "GO111MODULE", "off", "modules disabled by GO111MODULE=off"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(c.env, c.value)
			_, err := downloadedOrigin(lodiaAPI, "v0.1.0-alpha.0")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("want an error with %q, got %v", c.want, err)
			}
		})
	}
}

func TestTheAPIModulePinsWhatTheMainModuleDoes(t *testing.T) {
	gomod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	apiGomod, err := os.ReadFile("../../api/go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if err := apiPins(gomod, apiGomod); err != nil {
		t.Fatal(err)
	}
}

func TestPinsThatDifferBetweenTheModulesAreRefused(t *testing.T) {
	const (
		lodia     = "go.lodia.io/lodia/api v0.0.0-20261114202616-f91168b1248d\n"
		lodiaNew  = "go.lodia.io/lodia/api v0.0.0-20261112004109-bf2882642645\n"
		cluster   = "sigs.k8s.io/cluster-api/api v1.15.0-beta.0\n"
		clusterGA = "sigs.k8s.io/cluster-api/api v1.15.0\n"
	)
	gomod := func(requires ...string) string {
		return "module m\nrequire (\n" + strings.Join(requires, "") + ")\n"
	}
	replacing := func(gomod, replace string) string {
		return gomod + "replace " + replace + "\n"
	}
	cases := []struct {
		name, root, api, want string
	}{
		{"the same pins", gomod(lodia, cluster), gomod(cluster, lodia), ""},
		{"another Lodia", gomod(lodia, cluster), gomod(lodiaNew, cluster), "go.lodia.io/lodia/api is v0.0.0-20261112004109-bf2882642645 in api/go.mod and v0.0.0-20261114202616-f91168b1248d in go.mod"},
		{"another Cluster API", gomod(lodia, cluster), gomod(lodia, clusterGA), "sigs.k8s.io/cluster-api/api is v1.15.0 in api/go.mod and v1.15.0-beta.0 in go.mod"},
		{"both another", gomod(lodia, cluster), gomod(lodiaNew, clusterGA), "go.lodia.io/lodia/api is v0.0.0-20261112004109-bf2882642645 in api/go.mod and v0.0.0-20261114202616-f91168b1248d in go.mod; sigs.k8s.io/cluster-api/api is v1.15.0"},
		{"no Lodia in the API module", gomod(lodia, cluster), gomod(cluster), "api/go.mod requires no go.lodia.io/lodia/api"},
		{"no Cluster API in the API module", gomod(lodia, cluster), gomod(lodia), "api/go.mod requires no sigs.k8s.io/cluster-api/api"},
		{"no Lodia in the main module", gomod(cluster), gomod(lodia, cluster), "go.mod requires no go.lodia.io/lodia/api"},
		{"the main module's replace of the API module", replacing(gomod(lodia, cluster), "go.lodia.io/cluster-api-provider-lodia/api => ./api"), gomod(lodia, cluster), ""},
		{"a replace of Lodia by a version in the API module", gomod(lodia, cluster), replacing(gomod(lodia, cluster), "go.lodia.io/lodia/api => go.lodia.io/lodia/api v0.0.0-20261112004109-bf2882642645"), "api/go.mod replaces go.lodia.io/lodia/api"},
		{"a replace of Lodia by a version in the main module", replacing(gomod(lodia, cluster), "go.lodia.io/lodia/api => go.lodia.io/lodia/api v0.0.0-20261112004109-bf2882642645"), gomod(lodia, cluster), "go.mod replaces go.lodia.io/lodia/api"},
		{"a replace of Lodia by a directory in the main module", replacing(gomod(lodia, cluster), "go.lodia.io/lodia/api => ../lodia/api"), gomod(lodia, cluster), "go.mod replaces go.lodia.io/lodia/api"},
		{"a replace of Lodia at a version in the API module", gomod(lodia, cluster), replacing(gomod(lodia, cluster), "go.lodia.io/lodia/api v0.0.0-20261114202616-f91168b1248d => ../lodia/api"), "api/go.mod replaces go.lodia.io/lodia/api"},
		{"a replace of Cluster API's API in the API module", gomod(lodia, cluster), replacing(gomod(lodia, cluster), "sigs.k8s.io/cluster-api/api => sigs.k8s.io/cluster-api/api v1.15.0"), "api/go.mod replaces sigs.k8s.io/cluster-api/api"},
		{"a replace of Cluster API's API in the main module", replacing(gomod(lodia, cluster), "sigs.k8s.io/cluster-api/api => sigs.k8s.io/cluster-api/api v1.15.0"), gomod(lodia, cluster), "go.mod replaces sigs.k8s.io/cluster-api/api"},
		{"a replace of Cluster API in the main module", replacing(gomod(lodia, cluster), "sigs.k8s.io/cluster-api => sigs.k8s.io/cluster-api v1.15.0"), gomod(lodia, cluster), "go.mod replaces sigs.k8s.io/cluster-api, which"},
		{"a replace of Cluster API in the API module", gomod(lodia, cluster), replacing(gomod(lodia, cluster), "sigs.k8s.io/cluster-api => sigs.k8s.io/cluster-api v1.15.0"), "api/go.mod replaces sigs.k8s.io/cluster-api, which"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := apiPins([]byte(c.root), []byte(c.api))
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("want accepted, got %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("want an error with %q, got %v", c.want, err)
			}
		})
	}
}
