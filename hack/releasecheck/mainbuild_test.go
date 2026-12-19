// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"path/filepath"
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
	w := readWorkflow(t, ciWorkflow)
	job := w.Jobs[publishJob]

	if diff := cmp.Diff(want, job.Steps); diff != "" {
		t.Errorf("the steps of the job (-want +got):\n%s", diff)
	}
	if w.Env != nil || job.Env != nil {
		t.Errorf("the workflow sets the environment %v and the job %v, which every make call of the job reads", w.Env, job.Env)
	}
	if job.ContinueOnError != nil {
		t.Errorf("the job sets continue-on-error %v, so a build that failed leaves the run green", job.ContinueOnError)
	}
}

func TestABuildOfMainHasThePseudoVersionOfACommitWithNoReleaseBeforeIt(t *testing.T) {
	repo := t.TempDir()
	gitOutput(t, repo, "init", "--quiet", "--bare")
	for key, value := range map[string]string{
		"GIT_AUTHOR_NAME": "test", "GIT_AUTHOR_EMAIL": "test@example.invalid", "GIT_AUTHOR_DATE": "2026-12-18T09:00:00+02:00",
		"GIT_COMMITTER_NAME": "test", "GIT_COMMITTER_EMAIL": "test@example.invalid", "GIT_COMMITTER_DATE": "2026-12-19T01:37:26+02:00",
	} {
		t.Setenv(key, value)
	}
	commit := gitOutput(t, repo, "commit-tree", "-m", "A change", gitOutput(t, repo, "hash-object", "-t", "tree", "-w", os.DevNull))
	gitOutput(t, repo, "update-ref", "HEAD", commit)

	t.Setenv("GIT_DIR", repo)
	t.Setenv("TZ", "America/New_York")
	got, stderr, err := runMake(t, "main-tag")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if want := module.PseudoVersion("v0", "", time.Date(2026, time.December, 18, 23, 37, 26, 0, time.UTC), commit[:12]); strings.TrimSpace(got) != want {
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
		edit  = "Say it better"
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
		{"a build after a newer one and an edit by hand", []string{newer, edit, build}, []string{edit, newer, start}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			remote, out := remoteWithBuilds(t, start), t.TempDir()
			for run, tag := range tt.published {
				if tag == edit {
					gitOutput(t, remote, "update-ref", "refs/heads/builds", commitOnBuilds(t, remote, edit))
					continue
				}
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

func TestABuildFailsWhenANewerOneComesBeforeItsPush(t *testing.T) {
	remote, out, hooks := remoteWithBuilds(t, "Say what this branch holds"), releaseOf(t), t.TempDir()
	newer := commitOnBuilds(t, remote, "v0.0.0-20261220090000-0123456789ab")
	hook := "#!/bin/sh\nunset GIT_DIR GIT_INDEX_FILE\ngit -C '" + remote + "' update-ref refs/heads/builds " + newer + "\n"
	if err := os.WriteFile(filepath.Join(hooks, "post-commit"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", hooks)

	_, stderr, err := runMake(t, "publish-build", "BUILDS_REMOTE="+remote, "RELEASE_DIR="+out, "IMAGE_TAG=v0.0.0-20261219143726-b4542c84060c")

	if err == nil || !strings.Contains(stderr, "[rejected]") {
		t.Errorf("publish-build ended with %v, want its push rejected:\n%s", err, stderr)
	}
	if got := gitOutput(t, remote, "rev-parse", "builds"); got != newer {
		t.Errorf("the branch is at %s, want the newer build's %s", got, newer)
	}
}

func TestABuildIsNotPublishedToARemoteWithoutTheBranch(t *testing.T) {
	remote := remoteWithBuilds(t, "Say what this branch holds")
	gitOutput(t, remote, "update-ref", "-d", "refs/heads/builds")

	if out, _, err := runMake(t, "publish-build", "BUILDS_REMOTE="+remote, "RELEASE_DIR="+releaseOf(t), "IMAGE_TAG=v0.0.0-20261219143726-b4542c84060c"); err == nil {
		t.Errorf("publish-build succeeded:\n%s", out)
	}
	if refs := gitOutput(t, remote, "for-each-ref"); refs != "" {
		t.Errorf("the remote has got the refs\n%s", refs)
	}
}

func TestABuildIsPublishedToTheRepository(t *testing.T) {
	out, stderr, err := runMake(t, "-n", "publish-build", "IMAGE_TAG=v0.0.0-20261219143726-b4542c84060c")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}

	if want := "git clone --quiet --branch builds --single-branch https://github.com/lodia-io/cluster-api-provider-lodia.git "; !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, out)
	}
}

func releaseOf(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, file := range []string{componentsYML, bundleJSON} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func commitOnBuilds(t *testing.T, remote, subject string) string {
	t.Helper()
	return gitOutput(t, remote, "commit-tree", "-p", "builds", "-m", subject, "builds^{tree}")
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
