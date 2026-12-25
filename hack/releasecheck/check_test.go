// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"go.lodia.io/cluster-api-provider-lodia/test/pin"
)

const (
	apiVersion = "apiVersion: clusterctl.cluster.x-k8s.io/v1alpha3\nkind: Metadata\n"
	green      = "https://example.test/runs/1"
	upgradePin = pin.File
)

func series(entries ...string) string {
	var b strings.Builder
	b.WriteString(apiVersion + "releaseSeries:\n")
	for _, entry := range entries {
		var major, minor int
		var contract string
		if _, err := fmt.Sscanf(strings.ReplaceAll(entry, ".", " "), "%d %d %s", &major, &minor, &contract); err != nil {
			panic(err)
		}
		fmt.Fprintf(&b, "- major: %d\n  minor: %d\n  contract: %s\n", major, minor, contract)
	}
	return b.String()
}

func crd(labels ...string) string {
	var b strings.Builder
	b.WriteString("apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: things.example.test\n  labels:\n    cluster.x-k8s.io/provider: control-plane-lodia\n")
	for _, label := range labels {
		fmt.Fprintf(&b, "    %s: v1alpha1\n", label)
	}
	b.WriteString("spec:\n  group: example.test\n")
	return b.String()
}

type repository struct {
	t   *testing.T
	dir string
}

func newRepository(t *testing.T) *repository {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "Test",
		"GIT_AUTHOR_EMAIL":    "test@example.test",
		"GIT_COMMITTER_NAME":  "Test",
		"GIT_COMMITTER_EMAIL": "test@example.test",
	} {
		t.Setenv(k, v)
	}
	r := &repository{t: t, dir: t.TempDir()}
	r.git("init", "--quiet", "--initial-branch=main")
	return r
}

func (r *repository) git(args ...string) string {
	r.t.Helper()
	out, err := exec.CommandContext(r.t.Context(), "git", append([]string{"-C", r.dir}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *repository) write(path, content string) {
	r.t.Helper()
	full := filepath.Join(r.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repository) commit(metadata string) string {
	r.t.Helper()
	r.write(metadataFile, metadata)
	r.git("add", metadataFile)
	r.git("commit", "--quiet", "--allow-empty", "--message", "metadata")
	return r.git("rev-parse", "HEAD")
}

func upgradePinOf(version string) string {
	return fmt.Sprintf("version: %s\ncomponents: %s\nmetadata: %s\n", version, strings.Repeat("a", 64), strings.Repeat("b", 64))
}

func (r *repository) commitWithPin(metadata, pin string) string {
	r.t.Helper()
	r.write(upgradePin, pin)
	r.git("add", upgradePin)
	return r.commit(metadata)
}

const anySignature = "\n-----BEGIN SSH SIGNATURE-----\nAAAA\n-----END SSH SIGNATURE-----"

func (r *repository) tagRelease(tag, sha string) {
	r.t.Helper()
	r.git("tag", "--annotate", "--message", tag+anySignature, tag, sha)
}

func (r *repository) tagAPI(tag, sha string) {
	r.t.Helper()
	r.git("tag", "--annotate", "--message", "api/"+tag+anySignature, "api/"+tag, sha)
}

func (r *repository) originMain(sha string) {
	r.t.Helper()
	r.git("update-ref", originMain, sha)
}

type fakeCI struct {
	runs        []Run
	err         error
	asked       []string
	releases    []string
	releasesErr error
}

func (f *fakeCI) Runs(_ context.Context, sha string) ([]Run, error) {
	f.asked = append(f.asked, sha)
	return f.runs, f.err
}

func (f *fakeCI) Releases(context.Context) ([]string, error) {
	return f.releases, f.releasesErr
}

func greenRuns() []Run {
	return []Run{{URL: green, Status: "completed", Conclusion: "success"}}
}

func TestTheTagCheckRefuses(t *testing.T) {
	forbidden := errors.New("listing the runs of ci.yml answered 403: the token needs actions: read")
	tests := []struct {
		name     string
		tag      string
		metadata string
		tags     []string
		released []string
		offMain  bool
		noRelTag bool
		noAPITag bool
		runs     []Run
		ciErr    error
		want     string
	}{
		{name: "a tag that is a release", tag: "v0.1.0", metadata: series("0.1.v1beta2"), runs: greenRuns()},
		{name: "a pre-release", tag: "v0.1.0-alpha.1", metadata: series("0.1.v1beta2"), tags: []string{"v0.1.0-alpha.0"}, runs: greenRuns()},
		{name: "the series of a newer minor beside the old", tag: "v0.2.0-alpha.1", metadata: series("0.1.v1beta2", "0.2.v1beta2"), tags: []string{"v0.1.0", "v0.1.1"}, runs: greenRuns()},
		{name: "tags that clusterctl does not list", tag: "v0.1.0", metadata: series("0.1.v1beta2"), tags: []string{"api/v0.3.0", "latest", "v0.1"}, runs: greenRuns()},
		{name: "a tag that is not a version", tag: "latest", metadata: series("0.1.v1beta2"), runs: greenRuns(), want: "not a semantic version"},
		{name: "a tag with two components", tag: "v0.1", metadata: series("0.1.v1beta2"), runs: greenRuns(), want: "not a semantic version"},
		{name: "a tag without the v", tag: "0.1.0", metadata: series("0.1.v1beta2"), runs: greenRuns(), want: "not written vMAJOR.MINOR.PATCH"},
		{name: "a tag with a space", tag: " v0.1.0", metadata: series("0.1.v1beta2"), noRelTag: true, noAPITag: true, runs: greenRuns(), want: "not written vMAJOR.MINOR.PATCH"},
		{name: "a tag with build metadata", tag: "v0.1.0+build.1", metadata: series("0.1.v1beta2"), runs: greenRuns(), want: "build metadata"},
		{name: "a tag whose series is missing", tag: "v0.2.0", metadata: series("0.1.v1beta2"), runs: greenRuns(), want: "no release series 0.2"},
		{name: "a tag whose major has no series", tag: "v1.1.0", metadata: series("0.1.v1beta2"), runs: greenRuns(), want: "no release series 1.1"},
		{name: "a tag of an older series that was dropped", tag: "v0.2.0", metadata: series("0.2.v1beta2"), tags: []string{"v0.1.0"}, runs: greenRuns(), want: "no release series for the tags v0.1.0"},
		{name: "every tag of a dropped series is named", tag: "v0.3.0", metadata: series("0.3.v1beta2"), tags: []string{"v0.1.0", "v0.2.0-rc.1"}, runs: greenRuns(), want: "v0.1.0, v0.2.0-rc.1"},
		{name: "a metadata.yaml without series", tag: "v0.1.0", metadata: apiVersion + "releaseSeries: []\n", runs: greenRuns(), want: "releaseSeries is empty"},
		{name: "a metadata.yaml of another kind", tag: "v0.1.0", metadata: "apiVersion: clusterctl.cluster.x-k8s.io/v1alpha3\nkind: Other\nreleaseSeries:\n- {major: 0, minor: 1, contract: v1beta2}\n", runs: greenRuns(), want: `no kind "Other"`},
		{name: "a metadata.yaml without an apiVersion", tag: "v0.1.0", metadata: "kind: Metadata\nreleaseSeries:\n- {major: 0, minor: 1, contract: v1beta2}\n", runs: greenRuns(), want: "unexpected apiVersion"},
		{name: "no tag of the release", tag: "v0.1.0", metadata: series("0.1.v1beta2"), noRelTag: true, runs: greenRuns(), want: "the tag v0.1.0 does not exist here"},
		{name: "a tag of the release for another version", tag: "v0.1.0", metadata: series("0.1.v1beta2"), tags: []string{"v0.1.1"}, noRelTag: true, runs: greenRuns(), want: "the tag v0.1.0 does not exist here"},
		{name: "a tag of the release at another commit", tag: "v0.1.0", metadata: series("0.1.v1beta2"), tags: []string{"v0.1.0"}, noRelTag: true, runs: greenRuns(), want: "the tag v0.1.0 is at"},
		{name: "no tag of the API module", tag: "v0.1.0", metadata: series("0.1.v1beta2"), noAPITag: true, runs: greenRuns(), want: "the tag api/v0.1.0 does not exist here"},
		{name: "a tag of the API module for another version", tag: "v0.1.0", metadata: series("0.1.v1beta2"), tags: []string{"api/v0.1.1"}, noAPITag: true, runs: greenRuns(), want: "the tag api/v0.1.0 does not exist here"},
		{name: "a tag of the API module at another commit", tag: "v0.1.0", metadata: series("0.1.v1beta2"), tags: []string{"api/v0.1.0"}, noAPITag: true, runs: greenRuns(), want: "the tag api/v0.1.0 is at"},
		{name: "a commit off main", tag: "v0.1.0", metadata: series("0.1.v1beta2"), offMain: true, runs: greenRuns(), want: "is not on origin/main"},
		{name: "a run that failed", tag: "v0.1.0", metadata: series("0.1.v1beta2"), runs: []Run{{URL: green, Status: "completed", Conclusion: "failure"}}, want: "ended as failure"},
		{name: "a run that was cancelled", tag: "v0.1.0", metadata: series("0.1.v1beta2"), runs: []Run{{URL: green, Status: "completed", Conclusion: "cancelled"}}, want: "ended as cancelled"},
		{name: "a run that was skipped", tag: "v0.1.0", metadata: series("0.1.v1beta2"), runs: []Run{{URL: green, Status: "completed", Conclusion: "skipped"}}, want: "ended as skipped"},
		{name: "a run still going", tag: "v0.1.0", metadata: series("0.1.v1beta2"), runs: []Run{{URL: green, Status: "in_progress"}}, want: "is in_progress"},
		{name: "a run still queued", tag: "v0.1.0", metadata: series("0.1.v1beta2"), runs: []Run{{URL: green, Status: "queued"}}, want: "is queued"},
		{name: "a run that waits", tag: "v0.1.0", metadata: series("0.1.v1beta2"), runs: []Run{{URL: green, Status: "waiting"}}, want: "is waiting"},
		{name: "no run at all", tag: "v0.1.0", metadata: series("0.1.v1beta2"), want: "no run for the push"},
		{name: "one run green and one not", tag: "v0.1.0", metadata: series("0.1.v1beta2"), runs: append(greenRuns(), Run{URL: "https://example.test/runs/2", Status: "completed", Conclusion: "failure"}), want: "runs/2 ended as failure"},
		{name: "a 403 from GitHub", tag: "v0.1.0", metadata: series("0.1.v1beta2"), ciErr: forbidden, want: "answered 403"},
		{name: "a published release of a newer minor is not in the line", tag: "v0.1.0-alpha.1", metadata: series("0.1.v1beta2"), released: []string{"v0.2.0"}, runs: greenRuns()},
		{name: "a published release of a newer major with the same minor is not in the line", tag: "v0.1.0-alpha.1", metadata: series("0.1.v1beta2"), released: []string{"v1.1.0"}, runs: greenRuns()},
		{name: "a tag below the published release of its line", tag: "v0.1.0-alpha.0", metadata: series("0.1.v1beta2"), released: []string{"v0.1.0-alpha.2"}, runs: greenRuns(), want: "v0.1.0-alpha.2 is published in the line 0.1, and v0.1.0-alpha.0 is not above it"},
		{name: "the tag of a published release", tag: "v0.1.0-alpha.2", metadata: series("0.1.v1beta2"), released: []string{"v0.1.0-alpha.1", "v0.1.0-alpha.2"}, runs: greenRuns(), want: "v0.1.0-alpha.2 is published in the line 0.1, and v0.1.0-alpha.2 is not above it"},
		{name: "a pre-release of a line whose stable release is published", tag: "v0.1.0-rc.1", metadata: series("0.1.v1beta2"), released: []string{"v0.1.0"}, runs: greenRuns(), want: "v0.1.0 is published in the line 0.1"},
		{name: "a tag below a published patch", tag: "v0.1.0", metadata: series("0.1.v1beta2"), released: []string{"v0.1.1"}, runs: greenRuns(), want: "v0.1.1 is published in the line 0.1"},
		{name: "the newest of the releases above the tag is named", tag: "v0.1.0-alpha.0", metadata: series("0.1.v1beta2"), released: []string{"v0.1.0-alpha.1", "v0.1.0-alpha.10", "v0.1.0-alpha.2"}, runs: greenRuns(), want: "v0.1.0-alpha.10 is published"},
		{name: "a name that is not a version among the releases", tag: "v0.1.0-alpha.0", metadata: series("0.1.v1beta2"), released: []string{"nightly", "v0.1.0-alpha.1"}, runs: greenRuns(), want: "v0.1.0-alpha.1 is published"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepository(t)
			base := r.commit(series("0.1.v1beta2"))
			r.originMain(base)
			if tt.offMain {
				r.git("switch", "--quiet", "--create", "topic")
			}
			sha := r.commit(tt.metadata)
			if !tt.offMain {
				r.originMain(sha)
			}
			for _, tag := range tt.tags {
				r.git("tag", tag, base)
			}
			if !tt.noRelTag {
				r.tagRelease(tt.tag, sha)
			}
			if !tt.noAPITag {
				r.tagAPI(tt.tag, sha)
			}
			ci := &fakeCI{runs: tt.runs, err: tt.ciErr, releases: tt.released}

			got, err := checkTag(t.Context(), r.dir, ci, tt.tag, "HEAD")

			if tt.want == "" {
				if err != nil {
					t.Fatalf("want the tag accepted, got %v", err)
				}
				if got != sha {
					t.Errorf("accepted on %s, want %s", got, sha)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want an error containing %q, got %v", tt.want, err)
			}
		})
	}
}

func TestTheTagCheckReadsMetadataAtTheCommit(t *testing.T) {
	r := newRepository(t)
	older := r.commit(series("0.1.v1beta2"))
	newer := r.commit(series("0.1.v1beta2", "0.2.v1beta2"))
	r.originMain(newer)
	r.tagRelease("v0.2.0", newer)
	r.tagAPI("v0.2.0", newer)

	if _, err := checkTag(t.Context(), r.dir, &fakeCI{runs: greenRuns()}, "v0.2.0", older); err == nil || !strings.Contains(err.Error(), "no release series 0.2") {
		t.Errorf("a tag on the commit before the series was added: want its refusal, got %v", err)
	}
	if _, err := checkTag(t.Context(), r.dir, &fakeCI{runs: greenRuns()}, "v0.2.0", newer); err != nil {
		t.Errorf("a tag on the commit that added the series: %v", err)
	}
}

func TestTheTagCheckAsksForTheCommitsFullSHAEvenWhenGivenATag(t *testing.T) {
	r := newRepository(t)
	sha := r.commit(series("0.1.v1beta2"))
	r.originMain(sha)
	r.git("tag", "--annotate", "--message", "v0.1.0-alpha.0", "v0.1.0-alpha.0", sha)
	r.tagRelease("v0.1.0-alpha.1", sha)
	r.tagAPI("v0.1.0-alpha.1", sha)
	tagObject := r.git("rev-parse", "v0.1.0-alpha.0")
	if tagObject == sha {
		t.Fatal("the annotated tag is not its own object")
	}

	for _, commit := range []string{"HEAD", "main", "v0.1.0-alpha.0", sha[:12]} {
		ci := &fakeCI{runs: greenRuns()}
		got, err := checkTag(t.Context(), r.dir, ci, "v0.1.0-alpha.1", commit)
		if err != nil {
			t.Fatalf("%s: %v", commit, err)
		}
		if diff := cmp.Diff([]string{sha}, ci.asked); diff != "" || got != sha {
			t.Errorf("%s: asked CI about (-want +got):\n%s\nreturned %s", commit, diff, got)
		}
	}
}

func TestTheTagCheckDoesNotAskCIAboutATagBelowAPublishedRelease(t *testing.T) {
	r := newRepository(t)
	sha := r.commit(series("0.1.v1beta2"))
	r.originMain(sha)
	r.tagRelease("v0.1.0-alpha.0", sha)
	r.tagAPI("v0.1.0-alpha.0", sha)
	ci := &fakeCI{runs: greenRuns(), releases: []string{"v0.1.0-alpha.1"}}

	if _, err := checkTag(t.Context(), r.dir, ci, "v0.1.0-alpha.0", "HEAD"); err == nil {
		t.Fatal("want a refusal")
	}
	if len(ci.asked) != 0 {
		t.Errorf("asked CI about %v", ci.asked)
	}
}

func TestTheTagCheckDoesNotAskCIAboutACommitOffMain(t *testing.T) {
	r := newRepository(t)
	r.originMain(r.commit(series("0.1.v1beta2")))
	r.git("switch", "--quiet", "--create", "topic")
	r.commit(series("0.1.v1beta2"))
	ci := &fakeCI{runs: greenRuns()}

	if _, err := checkTag(t.Context(), r.dir, ci, "v0.1.0", "HEAD"); err == nil {
		t.Fatal("want a refusal")
	}
	if len(ci.asked) != 0 {
		t.Errorf("asked CI about %v", ci.asked)
	}
}

func TestTheTagCheckNamesEveryTagThatIsNotAtTheCommit(t *testing.T) {
	r := newRepository(t)
	older := r.commit(series("0.1.v1beta2"))
	newer := r.commit(series("0.1.v1beta2"))
	r.originMain(newer)
	r.tagRelease("v0.1.0", older)
	r.tagAPI("v0.1.0", older)
	ci := &fakeCI{runs: greenRuns()}

	_, err := checkTag(t.Context(), r.dir, ci, "v0.1.0", newer)

	for _, want := range []string{"the tag v0.1.0 is at " + older, "the tag api/v0.1.0 is at " + older} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q among the problems, got %v", want, err)
		}
	}
	if len(ci.asked) != 0 {
		t.Errorf("asked CI about %v", ci.asked)
	}
}

func TestTheTagCheckRefusesATagWithoutASignature(t *testing.T) {
	for _, unsigned := range []string{"v0.1.0", "api/v0.1.0"} {
		for kind, options := range map[string][]string{"a lightweight": nil, "an annotated": {"--annotate", "--message", "not signed"}} {
			t.Run(kind+" "+unsigned, func(t *testing.T) {
				r := newRepository(t)
				sha := r.commit(series("0.1.v1beta2"))
				r.originMain(sha)
				r.tagRelease("v0.1.0", sha)
				r.tagAPI("v0.1.0", sha)
				r.git(slices.Concat([]string{"tag", "--force"}, options, []string{unsigned, sha})...)

				_, err := checkTag(t.Context(), r.dir, &fakeCI{runs: greenRuns()}, "v0.1.0", sha)

				if want := "the tag " + unsigned + " is not annotated and signed: make it with git tag -s"; err == nil || err.Error() != want {
					t.Errorf("want %q, got %v", want, err)
				}
			})
		}
	}
}

func TestTheTagCheckAsksOriginMainNotTheLocalMain(t *testing.T) {
	r := newRepository(t)
	r.originMain(r.commit(series("0.1.v1beta2")))
	r.commit(series("0.1.v1beta2"))
	ci := &fakeCI{runs: greenRuns()}

	if _, err := checkTag(t.Context(), r.dir, ci, "v0.1.0", "HEAD"); err == nil || !strings.Contains(err.Error(), "is not on origin/main") {
		t.Errorf("a commit only on the local main: want its refusal, got %v", err)
	}
	if len(ci.asked) != 0 {
		t.Errorf("asked CI about %v", ci.asked)
	}
}

func TestTheTagCheckRefusesWithoutOriginMainOrACommit(t *testing.T) {
	r := newRepository(t)
	r.commit(series("0.1.v1beta2"))

	if _, err := checkTag(t.Context(), r.dir, &fakeCI{runs: greenRuns()}, "v0.1.0", "HEAD"); err == nil || !strings.Contains(err.Error(), "origin/main does not exist") {
		t.Errorf("without origin/main: want its refusal, got %v", err)
	}
	r.originMain(r.git("rev-parse", "HEAD"))
	if _, err := checkTag(t.Context(), r.dir, &fakeCI{runs: greenRuns()}, "v0.1.0", "no-such-commit"); err == nil {
		t.Error("a commit that does not exist: want a refusal")
	}
}

func TestTheMetadataCheck(t *testing.T) {
	v1beta2 := "cluster.x-k8s.io/v1beta2"
	tests := []struct {
		name   string
		head   string
		base   string
		labels [][]string
		want   string
	}{
		{name: "nothing changed", head: series("0.1.v1beta2"), base: series("0.1.v1beta2"), labels: [][]string{{v1beta2}, {v1beta2}}},
		{name: "a series added", head: series("0.1.v1beta2", "0.2.v1beta2"), base: series("0.1.v1beta2"), labels: [][]string{{v1beta2}}},
		{name: "the series reordered", head: series("0.2.v1beta2", "0.1.v1beta2"), base: series("0.1.v1beta2", "0.2.v1beta2"), labels: [][]string{{v1beta2}}},
		{name: "the newest series is not the last in the file", head: series("0.2.v1beta2", "0.1.v1beta1"), base: series("0.1.v1beta1"), labels: [][]string{{v1beta2}}},
		{name: "the newest series is not the first in the file", head: series("0.1.v1beta2", "0.2.v1beta1"), base: series("0.1.v1beta2"), labels: [][]string{{v1beta2}}, want: "has the contract label v1beta2, and the newest series 0.2 of metadata.yaml has the contract v1beta1"},
		{name: "a newer major with an older minor is the newest", head: series("0.9.v1beta1", "1.0.v1beta2"), base: series("0.9.v1beta1"), labels: [][]string{{v1beta2}}},
		{name: "the contract differs from a label", head: series("0.1.v1beta1"), base: series("0.1.v1beta1"), labels: [][]string{{v1beta2}}, want: "has the contract label v1beta2, and the newest series 0.1 of metadata.yaml has the contract v1beta1"},
		{name: "the contract differs from the label of one of two CRDs", head: series("0.1.v1beta2"), base: series("0.1.v1beta2"), labels: [][]string{{v1beta2}, {"cluster.x-k8s.io/v1beta1"}}, want: "has the contract label v1beta1"},
		{name: "a CRD without a contract label", head: series("0.1.v1beta2"), base: series("0.1.v1beta2"), labels: [][]string{{v1beta2}, {}}, want: "has 0 contract labels"},
		{name: "a CRD with two contract labels", head: series("0.1.v1beta2"), base: series("0.1.v1beta2"), labels: [][]string{{v1beta2, "cluster.x-k8s.io/v1beta1"}}, want: "has 2 contract labels"},
		{name: "a series dropped", head: series("0.2.v1beta2"), base: series("0.1.v1beta2", "0.2.v1beta2"), labels: [][]string{{v1beta2}}, want: "has the series 0.1"},
		{name: "a series replaced by the next", head: series("0.2.v1beta2"), base: series("0.1.v1beta2"), labels: [][]string{{v1beta2}}, want: "has the series 0.1"},
		{name: "a series with another contract", head: series("0.1.v1beta2", "0.2.v1beta2"), base: series("0.1.v1beta1"), labels: [][]string{{v1beta2}}, want: "the series 0.1 has the contract v1beta1 at the merge base with origin/main and v1beta2"},
		{name: "a metadata.yaml that is not metadata", head: "kind: Other\n", base: series("0.1.v1beta2"), labels: [][]string{{v1beta2}}, want: "metadata.yaml:"},
		{name: "a metadata.yaml on origin/main that is not metadata", head: series("0.1.v1beta2"), base: "releaseSeries: []\n", labels: [][]string{{v1beta2}}, want: "the merge base with origin/main: metadata.yaml at "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepository(t)
			r.originMain(r.commit(tt.base))
			r.write(metadataFile, tt.head)
			for i, labels := range tt.labels {
				r.write(fmt.Sprintf("%s/%d.yaml", crdsDir, i), crd(labels...))
			}

			err := checkMetadata(t.Context(), r.dir)

			if tt.want == "" {
				if err != nil {
					t.Fatalf("want the metadata accepted, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want an error containing %q, got %v", tt.want, err)
			}
		})
	}
}

func TestTheMetadataCheckComparesWithTheMergeBase(t *testing.T) {
	v1beta2 := "cluster.x-k8s.io/v1beta2"
	t.Run("a series dropped by a commit of the branch", func(t *testing.T) {
		r := newRepository(t)
		r.originMain(r.commit(series("0.1.v1beta2", "0.2.v1beta2")))
		r.commit(series("0.2.v1beta2"))
		r.write(crdsDir+"/0.yaml", crd(v1beta2))

		if err := checkMetadata(t.Context(), r.dir); err == nil || !strings.Contains(err.Error(), "has the series 0.1") {
			t.Errorf("want its refusal, got %v", err)
		}
	})
	t.Run("a series that main added after the branch point", func(t *testing.T) {
		r := newRepository(t)
		base := r.commit(series("0.1.v1beta2"))
		r.originMain(base)
		r.git("switch", "--quiet", "--create", "upstream")
		r.originMain(r.commit(series("0.1.v1beta2", "0.2.v1beta2")))
		r.git("switch", "--quiet", "--create", "topic", base)
		r.commit(series("0.1.v1beta2"))
		r.write(crdsDir+"/0.yaml", crd(v1beta2))

		if err := checkMetadata(t.Context(), r.dir); err != nil {
			t.Errorf("a branch that dropped nothing: %v", err)
		}
	})
	t.Run("a series dropped by a branch that main has left behind", func(t *testing.T) {
		r := newRepository(t)
		base := r.commit(series("0.1.v1beta2"))
		r.originMain(base)
		r.git("switch", "--quiet", "--create", "upstream")
		r.originMain(r.commit(series("0.1.v1beta2", "0.2.v1beta2")))
		r.git("switch", "--quiet", "--create", "topic", base)
		r.commit(series("0.3.v1beta2"))
		r.write(crdsDir+"/0.yaml", crd(v1beta2))

		if err := checkMetadata(t.Context(), r.dir); err == nil || !strings.Contains(err.Error(), "has the series 0.1") {
			t.Errorf("want its refusal, got %v", err)
		}
	})
	t.Run("a history that shares nothing with origin/main", func(t *testing.T) {
		r := newRepository(t)
		r.originMain(r.commit(series("0.1.v1beta2")))
		r.git("switch", "--quiet", "--orphan", "other")
		r.commit(series("0.2.v1beta2"))
		r.write(crdsDir+"/0.yaml", crd(v1beta2))

		if err := checkMetadata(t.Context(), r.dir); err == nil || !strings.Contains(err.Error(), "no merge base") {
			t.Errorf("want its refusal, got %v", err)
		}
	})
}

func TestTheMetadataCheckNamesEveryProblem(t *testing.T) {
	r := newRepository(t)
	r.originMain(r.commit(series("0.1.v1beta2", "0.2.v1beta2")))
	r.write(metadataFile, series("0.3.v1beta1"))
	r.write(crdsDir+"/0.yaml", crd("cluster.x-k8s.io/v1beta2"))

	err := checkMetadata(t.Context(), r.dir)

	for _, want := range []string{"has the contract label v1beta2", "has the series 0.1", "has the series 0.2"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q among the problems, got %v", want, err)
		}
	}
}

func TestTheMetadataCheckRefusesWithoutOriginMainOrCRDs(t *testing.T) {
	r := newRepository(t)
	r.commit(series("0.1.v1beta2"))

	if err := checkMetadata(t.Context(), r.dir); err == nil || !strings.Contains(err.Error(), "no CRD") {
		t.Errorf("without CRDs: want its refusal, got %v", err)
	}
	r.write(crdsDir+"/0.yaml", crd("cluster.x-k8s.io/v1beta2"))
	if err := checkMetadata(t.Context(), r.dir); err == nil || !strings.Contains(err.Error(), "origin/main does not exist") {
		t.Errorf("without origin/main: want its refusal, got %v", err)
	}
	r.originMain(r.git("rev-parse", "HEAD"))
	if err := checkMetadata(t.Context(), r.dir); err != nil {
		t.Errorf("with both: %v", err)
	}
}

func TestTheMetadataCheckAcceptsTheRepositoryItself(t *testing.T) {
	r := newRepository(t)
	for _, file := range []string{metadataFile, crdsDir + "/controlplane.lodia.io_lodiacontrolplanes.yaml", crdsDir + "/controlplane.lodia.io_lodiacontrolplanetemplates.yaml"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", file))
		if err != nil {
			t.Fatal(err)
		}
		r.write(file, string(raw))
	}
	r.git("add", ".")
	r.git("commit", "--quiet", "--message", "the repository")
	r.originMain(r.git("rev-parse", "HEAD"))

	if err := checkMetadata(t.Context(), r.dir); err != nil {
		t.Fatal(err)
	}
}

func TestTheTagCheckWantsTheUpgradePinAtTheNewestPublishedReleaseBelowTheTag(t *testing.T) {
	tests := []struct {
		name      string
		tag       string
		pin       string
		published []string
		gitTags   []string
		noUpgrade bool
		want      string
	}{
		{name: "the pin is the newest release below the tag", tag: "v0.1.0-alpha.3", pin: "v0.1.0-alpha.2", published: []string{"v0.1.0-alpha.1", "v0.1.0-alpha.2"}},
		{name: "the pin with upgrade false is the newest release below the tag", tag: "v0.1.0-alpha.3", pin: "v0.1.0-alpha.2", published: []string{"v0.1.0-alpha.1", "v0.1.0-alpha.2"}, noUpgrade: true},
		{name: "the pin with upgrade false is older than the newest release below the tag", tag: "v0.1.0-alpha.3", pin: "v0.1.0-alpha.1", published: []string{"v0.1.0-alpha.1", "v0.1.0-alpha.2"}, noUpgrade: true, want: "names v0.1.0-alpha.1, and the newest published release below v0.1.0-alpha.3 is v0.1.0-alpha.2"},
		{name: "the pin is the first release, the only one", tag: "v0.1.0-alpha.2", pin: "v0.1.0-alpha.1", published: []string{"v0.1.0-alpha.1"}},
		{name: "the pin is older than the newest release below the tag", tag: "v0.1.0-alpha.3", pin: "v0.1.0-alpha.1", published: []string{"v0.1.0-alpha.1", "v0.1.0-alpha.2"}, want: "names v0.1.0-alpha.1, and the newest published release below v0.1.0-alpha.3 is v0.1.0-alpha.2"},
		{name: "the pin names a release that is not published", tag: "v0.1.0-alpha.3", pin: "v0.1.0-alpha.2", published: []string{"v0.1.0-alpha.1"}, want: "names v0.1.0-alpha.2, and the newest published release below v0.1.0-alpha.3 is v0.1.0-alpha.1"},
		{name: "a tag without a release is not the newest", tag: "v0.1.0-alpha.3", pin: "v0.1.0-alpha.1", published: []string{"v0.1.0-alpha.1"}, gitTags: []string{"v0.1.0-alpha.2"}},
		{name: "a tag without a release is not accepted as the pin", tag: "v0.1.0-alpha.3", pin: "v0.1.0-alpha.2", published: []string{"v0.1.0-alpha.1"}, gitTags: []string{"v0.1.0-alpha.2"}, want: "newest published release below v0.1.0-alpha.3 is v0.1.0-alpha.1"},
		{name: "a release above the tag is not below it", tag: "v0.1.0-alpha.3", pin: "v0.1.0-alpha.2", published: []string{"v0.1.0-alpha.2", "v0.2.0-alpha.1", "v0.2.0"}},
		{name: "a pin that names a release above the tag", tag: "v0.1.0-alpha.3", pin: "v0.2.0", published: []string{"v0.1.0-alpha.2", "v0.2.0"}, want: "names v0.2.0, and the newest published release below v0.1.0-alpha.3 is v0.1.0-alpha.2"},
		{name: "a stable release is above its pre-releases", tag: "v0.1.0", pin: "v0.1.0-alpha.2", published: []string{"v0.1.0-alpha.1", "v0.1.0-alpha.2"}},
		{name: "a pre-release is below the stable release of its version", tag: "v0.1.1", pin: "v0.1.0-alpha.2", published: []string{"v0.1.0-alpha.2", "v0.1.0"}, want: "newest published release below v0.1.1 is v0.1.0"},
		{name: "the stable release is the pin of the next patch", tag: "v0.1.1", pin: "v0.1.0", published: []string{"v0.1.0-alpha.2", "v0.1.0"}},
		{name: "the newest of ten releases is the numeric one", tag: "v0.1.0-alpha.11", pin: "v0.1.0-alpha.10", published: []string{"v0.1.0-alpha.9", "v0.1.0-alpha.10", "v0.1.0-alpha.2"}},
		{name: "a name that is not a version is not a release", tag: "v0.1.0-alpha.3", pin: "v0.1.0-alpha.2", published: []string{"nightly", "v0.1.0-alpha.2", "latest"}},
		{name: "no release below the tag asks for no pin", tag: "v0.1.0-alpha.1", published: nil},
		{name: "releases only above the tag ask for no pin", tag: "v0.1.0-alpha.1", published: []string{"v0.2.0-alpha.1"}},
		{name: "a pin that is not written as a release", tag: "v0.1.0-alpha.3", pin: "main", published: []string{"v0.1.0-alpha.2"}, want: "test/pin/previous-release.yaml at"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepository(t)
			base := r.commit(series("0.1.v1beta2"))
			r.originMain(base)
			for _, tag := range tt.gitTags {
				r.git("tag", tag, base)
			}
			content := upgradePinOf(tt.pin)
			if tt.noUpgrade {
				content += "upgrade: false\n"
			}
			if tt.pin == "" {
				content = "not a pin: ["
			}
			sha := r.commitWithPin(series("0.1.v1beta2"), content)
			r.originMain(sha)
			r.tagRelease(tt.tag, sha)
			r.tagAPI(tt.tag, sha)
			ci := &fakeCI{runs: greenRuns(), releases: tt.published}

			got, err := checkTag(t.Context(), r.dir, ci, tt.tag, "HEAD")

			if tt.want == "" {
				if err != nil || got != sha {
					t.Fatalf("want the tag accepted on %s, got %s and %v", sha, got, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want an error containing %q, got %v", tt.want, err)
			}
			if len(ci.asked) != 0 {
				t.Errorf("asked CI about %v after the pin was refused", ci.asked)
			}
		})
	}
}

func TestTheTagCheckReadsThePinAtTheCommit(t *testing.T) {
	r := newRepository(t)
	older := r.commitWithPin(series("0.1.v1beta2"), upgradePinOf("v0.1.0-alpha.1"))
	newer := r.commitWithPin(series("0.1.v1beta2"), upgradePinOf("v0.1.0-alpha.2"))
	r.originMain(newer)
	r.tagRelease("v0.1.0-alpha.3", older)
	r.tagAPI("v0.1.0-alpha.3", older)
	published := []string{"v0.1.0-alpha.1", "v0.1.0-alpha.2"}

	if _, err := checkTag(t.Context(), r.dir, &fakeCI{runs: greenRuns(), releases: published}, "v0.1.0-alpha.3", older); err == nil || !strings.Contains(err.Error(), "names v0.1.0-alpha.1") {
		t.Errorf("the commit before the pin moved: want its refusal, got %v", err)
	}
	r.git("tag", "--delete", "v0.1.0-alpha.3", "api/v0.1.0-alpha.3")
	r.tagRelease("v0.1.0-alpha.3", newer)
	r.tagAPI("v0.1.0-alpha.3", newer)
	if _, err := checkTag(t.Context(), r.dir, &fakeCI{runs: greenRuns(), releases: published}, "v0.1.0-alpha.3", newer); err != nil {
		t.Errorf("the commit that moved the pin: %v", err)
	}
}

func TestTheTagCheckRefusesACommitWithoutThePinWhenAReleaseIsBelowTheTag(t *testing.T) {
	r := newRepository(t)
	sha := r.commit(series("0.1.v1beta2"))
	r.originMain(sha)
	r.tagRelease("v0.1.0-alpha.2", sha)
	r.tagAPI("v0.1.0-alpha.2", sha)

	_, err := checkTag(t.Context(), r.dir, &fakeCI{runs: greenRuns(), releases: []string{"v0.1.0-alpha.1"}}, "v0.1.0-alpha.2", "HEAD")

	if err == nil || !strings.Contains(err.Error(), pin.File) {
		t.Errorf("want the refusal to name %s, got %v", pin.File, err)
	}
}

func TestTheTagCheckFailsWhenThePublishedReleasesCannotBeRead(t *testing.T) {
	r := newRepository(t)
	sha := r.commitWithPin(series("0.1.v1beta2"), upgradePinOf("v0.1.0-alpha.1"))
	r.originMain(sha)
	r.tagRelease("v0.1.0-alpha.2", sha)
	r.tagAPI("v0.1.0-alpha.2", sha)
	ci := &fakeCI{runs: greenRuns(), releasesErr: errors.New("listing the releases: 500")}

	if _, err := checkTag(t.Context(), r.dir, ci, "v0.1.0-alpha.2", "HEAD"); err == nil || !strings.Contains(err.Error(), "listing the releases: 500") {
		t.Errorf("want the failure of the listing, got %v", err)
	}
}
