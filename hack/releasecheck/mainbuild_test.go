// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"golang.org/x/mod/module"
)

const (
	publishJob    = "publish"
	componentsYML = "control-plane-components.yaml"
	bundleJSON    = componentsYML + ".sigstore.json"
)

func TestABuildOfMainWaitsForEveryOtherJobOfCI(t *testing.T) {
	w := readWorkflow(t, ciWorkflow)

	waits := map[string]bool{}
	for _, name := range w.Jobs[publishJob].Needs.([]any) {
		waits[name.(string)] = true
	}
	want := map[string]bool{}
	for name := range w.Jobs {
		if name != publishJob {
			want[name] = true
		}
	}
	if diff := cmp.Diff(want, waits); diff != "" {
		t.Errorf("the jobs that %s of %s needs (-want +got):\n%s", publishJob, ciWorkflow, diff)
	}
}

func TestOnlyAPushToMainPublishesABuild(t *testing.T) {
	w := readWorkflow(t, ciWorkflow)

	if diff := cmp.Diff(map[string]any{"pull_request": nil, "push": map[string]any{"branches": []any{"main"}}}, w.On); diff != "" {
		t.Errorf("the triggers (-want +got):\n%s", diff)
	}
	if got, want := w.Jobs[publishJob].If, "github.event_name == 'push' && github.repository == 'lodia-io/cluster-api-provider-lodia'"; got != want {
		t.Errorf("the job runs if %q, want %q", got, want)
	}
	granted := map[string]map[string]string{"workflow": w.Permissions}
	for name, job := range w.Jobs {
		if job.Permissions != nil {
			granted[name] = job.Permissions
		}
	}
	if diff := cmp.Diff(map[string]map[string]string{
		"workflow": {"contents": "read"},
		publishJob: {"contents": "write", "packages": "write", "id-token": "write"},
	}, granted); diff != "" {
		t.Errorf("the permissions (-want +got):\n%s", diff)
	}
}

func TestABuildOfMainIsPublishedAsAReleaseIsButForItsNameAndTheComponentsAddress(t *testing.T) {
	release := map[string]step{}
	for _, s := range readRelease(t).Jobs["release"].Steps {
		action, _, _ := strings.Cut(s.Uses, "@")
		s.Run = strings.ReplaceAll(s.Run, "$GITHUB_REF_NAME", "$IMAGE_TAG")
		release[action+s.Name] = s
	}
	source, verify := release["actions/checkout"], release["Verify the signatures as a user does"]
	source.With = map[string]any{"persist-credentials": false}
	verify.Run += " RELEASE_WORKFLOW=lodia-io/cluster-api-provider-lodia/.github/workflows/ci.yml RELEASE_REF=refs/heads/main"
	want := []step{
		source, release["actions/setup-go"], release["sigstore/cosign-installer"],
		{Name: "Name the build", Run: `echo "IMAGE_TAG=$(make --no-print-directory main-tag)" >> "$GITHUB_ENV"`},
		release["Log in to the registry"],
		release["Push the image and render the components YAML"],
		release["Check the image and pull it without credentials"],
		release["Sign the image and the release files"],
		verify,
		{
			Name: "Publish the components YAML",
			Env:  map[string]string{"GH_TOKEN": "${{ github.token }}"},
			Run: "gh auth setup-git\n" +
				"git config --global user.name 'github-actions[bot]'\n" +
				"git config --global user.email '41898282+github-actions[bot]@users.noreply.github.com'\n" +
				`make publish-build IMAGE_TAG="$IMAGE_TAG"` + "\n",
		},
	}
	job := readWorkflow(t, ciWorkflow).Jobs[publishJob]

	if diff := cmp.Diff(want, job.Steps); diff != "" {
		t.Errorf("the steps of the job (-want +got):\n%s", diff)
	}
	if job.Env != nil || job.ContinueOnError != nil {
		t.Errorf("the job sets the environment %v and continue-on-error %v, want neither", job.Env, job.ContinueOnError)
	}
}

func TestABuildOfMainHasThePseudoVersionOfACommitWithNoReleaseBeforeIt(t *testing.T) {
	stamp, commit, _ := strings.Cut(gitOutput(t, root, "log", "-1", "--format=%ct %H"), " ")
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("TZ", "America/New_York")
	got, stderr, err := runMake(t, "main-tag")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if want := module.PseudoVersion("v0", "", time.Unix(seconds, 0).UTC(), commit[:12]); strings.TrimSpace(got) != want {
		t.Errorf("main-tag prints %q, want %q", got, want)
	}
}

func TestTheSignaturesOfABuildOfMainNameCI(t *testing.T) {
	out, stderr, err := runMake(t, "-n", "release-verify-signatures", "RELEASE_WORKFLOW=lodia-io/cluster-api-provider-lodia/.github/workflows/ci.yml", "RELEASE_REF=refs/heads/main")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}

	const identity = "--certificate-identity https://github.com/lodia-io/cluster-api-provider-lodia/.github/workflows/ci.yml@refs/heads/main "
	if named, pinned := strings.Count(out, "--certificate-identity "), strings.Count(out, identity); named == 0 || pinned != named {
		t.Errorf("%d of %d identities are %s in:\n%s", pinned, named, identity, out)
	}
}

func TestTheBranchBuildsMovesOnlyToANewerBuild(t *testing.T) {
	const (
		start = "Say what this branch holds"
		older = "v0.0.0-20261218230947-fffffffffffd"
		build = "v0.0.0-20261219143726-b4542c84060c"
		newer = "v0.0.0-20261220090000-0123456789ab"
	)
	for _, tt := range []struct {
		name      string
		published []string
		commits   []string
		holds     int
	}{
		{"the first build", []string{build}, []string{build, start}, 0},
		{"a build after an older one", []string{older, build}, []string{build, older, start}, 1},
		{"a build that is published again", []string{build, build}, []string{build, build, start}, 1},
		{"a build whose run ended after a newer one's", []string{newer, build}, []string{newer, start}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			remote, out := remoteWithBuilds(t, start), t.TempDir()
			for run, tag := range tt.published {
				for _, file := range []string{componentsYML, bundleJSON} {
					if err := os.WriteFile(filepath.Join(out, file), fmt.Appendf(nil, "%s of run %d", file, run), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if _, stderr, err := runMake(t, "publish-build", "BUILDS_REMOTE="+remote, "RELEASE_DIR="+out, "IMAGE_TAG="+tag); err != nil {
					t.Fatalf("%v\n%s", err, stderr)
				}
			}

			if diff := cmp.Diff(tt.commits, strings.Split(gitOutput(t, remote, "log", "--format=%s", "builds"), "\n")); diff != "" {
				t.Errorf("the commits of the branch, the newest first (-want +got):\n%s", diff)
			}
			for _, file := range []string{componentsYML, bundleJSON} {
				if got, want := gitOutput(t, remote, "show", "builds:"+file), fmt.Sprintf("%s of run %d", file, tt.holds); got != want {
					t.Errorf("the branch holds %q, want %q", got, want)
				}
			}
		})
	}
}

func TestABuildIsNotPublishedToARemoteWithoutTheBranch(t *testing.T) {
	remote := t.TempDir()
	gitOutput(t, remote, "init", "--quiet", "--bare")

	if out, _, err := runMake(t, "publish-build", "BUILDS_REMOTE="+remote, "RELEASE_DIR="+t.TempDir(), "IMAGE_TAG=v0.0.0-20261219143726-b4542c84060c"); err == nil {
		t.Errorf("publish-build succeeded:\n%s", out)
	}
}

func remoteWithBuilds(t *testing.T, subject string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+role+"_NAME", "test")
		t.Setenv("GIT_"+role+"_EMAIL", "test@example.invalid")
	}
	remote := t.TempDir()
	gitOutput(t, remote, "init", "--quiet", "--bare")
	first := gitOutput(t, remote, "commit-tree", "-m", subject, gitOutput(t, remote, "hash-object", "-t", "tree", "-w", os.DevNull))
	gitOutput(t, remote, "update-ref", "refs/heads/builds", first)
	return remote
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(t.Context(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}
