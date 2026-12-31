// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/core/reconcilers/machinedeployment/mdutil"
	"sigs.k8s.io/cluster-api/util/certs"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

const rotationPage = "docs/rotate-cluster-ca.md"

var (
	shownBlocks   = regexp.MustCompile("(?ms)^```sh\n(.*?\n)```$")
	shownTopology = regexp.MustCompile("(?ms)^```yaml\n(spec:\n.*?\n)```$")

	rotationKind      = lodiav1alpha1.GroupVersion.WithKind("CredentialRotation")
	kubeadmConfigKind = schema.GroupVersionKind{Group: "bootstrap.cluster.x-k8s.io", Version: "v1beta2", Kind: "KubeadmConfig"}
)

type rotationCommands struct{ save, create, wait, reissue, replace, list string }

func rotationName(cluster string) string { return cluster + "-cluster-ca" }

func rotationOf(key client.ObjectKey) (*rotationCommands, error) {
	raw, err := os.ReadFile(filepath.Join(root, rotationPage))
	if err != nil {
		return nil, err
	}
	names := strings.NewReplacer("-n demo", "-n "+key.Namespace, "namespace: demo", "namespace: "+key.Namespace, "demo-workers", workersName(key.Name), "demo", key.Name, "alice", "kubernetes-admin")
	manifests, blocks := shownManifests.FindAllStringSubmatch(string(raw), -1), shownBlocks.FindAllStringSubmatch(string(raw), -1)
	if len(manifests) != 1 || len(blocks) != 5 {
		return nil, fmt.Errorf("%s rotates the CA with %d manifests and %d blocks of commands, want 1 and 5", rotationPage, len(manifests), len(blocks))
	}
	block := func(i int) string { return names.Replace(blocks[i][1]) }
	return &rotationCommands{
		save:    "cat > " + rotationName(key.Name) + ".yaml <<'EOF'\n" + names.Replace(manifests[0][1]) + "EOF\n",
		create:  block(0),
		wait:    block(1),
		reissue: block(2),
		replace: block(3),
		list:    block(4),
	}, nil
}

// caHashes names the CAs of a bundle as the kubeadm bootstrap provider pins them.
func caHashes(bundle []byte) ([]string, error) {
	return (&secret.Certificate{Purpose: secret.ClusterCA, KeyPair: &certs.KeyPair{Cert: bundle}}).Hashes()
}

func requireCAs(ctx context.Context, k8s client.Reader, key client.ObjectKey, want int) ([]string, error) {
	copied := &corev1.Secret{}
	if err := k8s.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: secret.Name(key.Name, secret.ClusterCA)}, copied); err != nil {
		return nil, err
	}
	cas, err := caHashes(copied.Data[secret.TLSCrtDataName])
	if err != nil {
		return nil, err
	}
	if len(cas) != want {
		return nil, fmt.Errorf("Secret %s holds the CAs %v, want %d", copied.Name, cas, want)
	}
	return cas, nil
}

func requirePinned(ctx context.Context, k8s client.Reader, machine *clusterv1.Machine, cas []string) error {
	config := &unstructured.Unstructured{}
	config.SetGroupVersionKind(kubeadmConfigKind)
	if err := k8s.Get(ctx, client.ObjectKey{Namespace: machine.Namespace, Name: machine.Spec.Bootstrap.ConfigRef.Name}, config); err != nil {
		return err
	}
	pinned, _, err := unstructured.NestedStringSlice(config.Object, "spec", "joinConfiguration", "discovery", "bootstrapToken", "caCertHashes")
	if err != nil {
		return err
	}
	if !slices.Equal(pinned, cas) {
		return fmt.Errorf("Machine %s joins with the hashes %v, want %v", machine.Name, pinned, cas)
	}
	return nil
}

func requireRotated(ctx context.Context, k8s client.Reader, key client.ObjectKey) error {
	rotation := &lodiav1alpha1.CredentialRotation{}
	if err := k8s.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: rotationName(key.Name)}, rotation); err != nil {
		return err
	}
	if c := meta.FindStatusCondition(rotation.Status.Conditions, lodiav1alpha1.ConditionReady); c == nil || c.Status != metav1.ConditionTrue || c.Reason != lodiav1alpha1.ReasonCompleted {
		return fmt.Errorf("the Ready of CredentialRotation %s is %+v", rotation.Name, c)
	}
	return nil
}

func linksOf(ctx context.Context, k8s client.Reader, tenant *tenantAccess, key client.ObjectKey, nodes ...string) (snapshot, error) {
	cluster := &clusterv1.Cluster{}
	if err := k8s.Get(ctx, key, cluster); err != nil {
		return nil, err
	}
	probe := meta.FindStatusCondition(cluster.Status.Conditions, clusterv1.ClusterRemoteConnectionProbeCondition)
	if probe == nil || probe.Status != metav1.ConditionTrue {
		return nil, fmt.Errorf("RemoteConnectionProbe is %+v", probe)
	}
	links := snapshot{"Cluster " + cluster.Name: {"time of RemoteConnectionProbe", probe.LastTransitionTime.UTC().String()}}
	for _, name := range nodes {
		node := &corev1.Node{}
		if err := tenant.client.Get(ctx, client.ObjectKey{Name: name}, node); err != nil {
			return nil, err
		}
		i := slices.IndexFunc(node.Status.Conditions, func(c corev1.NodeCondition) bool {
			return c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue
		})
		if i < 0 {
			return nil, fmt.Errorf("the Node %s is not Ready: %+v", name, node.Status.Conditions)
		}
		links["Node "+name] = stamp{"time of Ready", node.Status.Conditions[i].LastTransitionTime.UTC().String()}
	}
	return links, nil
}

func requireReplaced(end, list string, want int) error {
	if _, err := time.Parse(time.RFC3339, end); err != nil {
		return fmt.Errorf("the rotation names no time of its end: %w", err)
	}
	rows := strings.Split(strings.TrimSpace(list), "\n")[1:]
	if len(rows) != want {
		return fmt.Errorf("%d Machines, want %d:\n%s", len(rows), want, list)
	}
	for _, row := range rows {
		if machine := strings.Fields(row); len(machine) != 3 || machine[1] < end || machine[2] != string(clusterv1.MachinePhaseRunning) {
			return fmt.Errorf("want each Machine Running and made since %s:\n%s", end, list)
		}
	}
	return nil
}

func TestThePageRotatesTheCAOfTheClusterThatItIsGiven(t *testing.T) {
	commands, err := rotationOf(client.ObjectKey{Namespace: "capi-join", Name: "w"})
	requireNoError(t, err)
	for _, c := range []struct{ step, commands, want string }{
		{"save", commands.save, "cat > w-cluster-ca.yaml <<'EOF'\napiVersion: lodia.io/v1alpha1\nkind: CredentialRotation\nmetadata:\n  name: w-cluster-ca\n  namespace: capi-join\nspec:\n  controlPlaneRef: {name: w}\n"},
		{"create", commands.create, "kubectl apply -f w-cluster-ca.yaml\n"},
		{"wait", commands.wait, "kubectl -n capi-join wait credentialrotation/w-cluster-ca --for=condition=Ready "},
		{"reissue", commands.reissue, "kubectl -n capi-join delete componentcredential " + credentialName("w") + "\n"},
		{"replace", commands.replace, "end=$(kubectl -n capi-join get credentialrotation w-cluster-ca "},
		{"list", commands.list, "kubectl -n capi-join get machines -l " + clusterv1.ClusterNameLabel + "=w "},
	} {
		if !strings.HasPrefix(c.commands, c.want) || strings.Contains(c.commands, "demo") || strings.Contains(c.commands, "alice") {
			t.Errorf("the commands that %s are\n%s\nwant them to begin with\n%s\nand to name no demo and no alice", c.step, c.commands, c.want)
		}
	}
}

// replacing returns the patch that the page's commands send, with a kubectl of its own that answers with this end.
func replacing(t *testing.T, key client.ObjectKey, end string) []byte {
	t.Helper()
	commands, err := rotationOf(key)
	requireNoError(t, err)
	bin := t.TempDir()
	kubectl := `#!/bin/sh
case "$*" in
"-n ` + key.Namespace + ` get credentialrotation ` + rotationName(key.Name) + ` -o jsonpath={.status.completionTime}") printf %s "$END" ;;
"-n ` + key.Namespace + ` patch machinedeployment ` + workersName(key.Name) + ` --type merge -p "*) shift 8; printf %s "$1" ;;
*) echo "unexpected: $*"; exit 1 ;;
esac
`
	requireNoError(t, os.WriteFile(filepath.Join(bin, "kubectl"), []byte(kubectl), 0o755))
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", commands.replace)
	cmd.Env = []string{"PATH=" + bin, "END=" + end}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	printed, patch, _ := strings.Cut(string(out), "\n")
	if printed != end {
		t.Errorf("the commands print %q as the end, want %q", printed, end)
	}
	return []byte(patch)
}

func TestThePagesEditReplacesTheWorkersAfterEachRotation(t *testing.T) {
	made := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	set := func(name string, at time.Time) *clusterv1.MachineSet {
		return &clusterv1.MachineSet{ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: metav1.NewTime(at)}}
	}
	first, second := made.Add(time.Hour), made.Add(25*time.Hour)
	workers := set("made with the cluster", made)
	replaced := set("made after the first rotation", first.Add(time.Minute))

	for _, c := range []struct {
		name string
		end  time.Time
		sets []*clusterv1.MachineSet
		kept string
	}{
		{"after the first rotation", first, []*clusterv1.MachineSet{workers}, ""},
		{"after the first rotation, twice", first, []*clusterv1.MachineSet{workers, replaced}, replaced.Name},
		{"after the second rotation", second, []*clusterv1.MachineSet{workers, replaced}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			deployment := &clusterv1.MachineDeployment{}
			requireNoError(t, yaml.UnmarshalStrict(replacing(t, scaleKey, c.end.Format(time.RFC3339)), deployment))
			current, _, _, _ := mdutil.FindNewAndOldMachineSets(deployment, c.sets, metav1.NewTime(c.end.Add(time.Second)))
			if kept := current != nil && current.Name == c.kept; kept != (c.kept != "") || current != nil && !kept {
				t.Errorf("the MachineSet that stays is %v, want %q", current, c.kept)
			}
		})
	}
}

func TestThePagesTopologyIsOneOfACluster(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(root, rotationPage))
	requireNoError(t, err)
	shown := shownTopology.FindAllSubmatch(raw, -1)
	if len(shown) != 1 {
		t.Fatalf("%s shows %d topologies, want 1", rotationPage, len(shown))
	}
	cluster := &clusterv1.Cluster{}
	requireNoError(t, yaml.UnmarshalStrict(shown[0][1], cluster))
	if workers := cluster.Spec.Topology.Workers.MachineDeployments; len(workers) != 1 || workers[0].Name == "" || workers[0].Rollout.After.IsZero() {
		t.Errorf("the page names %+v, want one MachineDeployment with a time", workers)
	}
}

func newCA(t *testing.T) (pem []byte, hash string) {
	t.Helper()
	ca := &secret.Certificate{Purpose: secret.ClusterCA}
	requireNoError(t, ca.Generate())
	hashes, err := ca.Hashes()
	requireNoError(t, err)
	return ca.KeyPair.Cert, hashes[0]
}

func TestAWorkerPinsEachCAThatTheSecretHoldsWhenItIsMade(t *testing.T) {
	replacedPEM, replaced := newCA(t)
	nextPEM, next := newCA(t)
	copied := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: scaleKey.Namespace, Name: secret.Name(scaleKey.Name, secret.ClusterCA)},
		Data:       map[string][]byte{secret.TLSCrtDataName: slices.Concat(replacedPEM, nextPEM)},
	}
	machine := workerMachine("w-md-0-a", "a", "node-a")
	machine.Spec.Bootstrap.ConfigRef.Name = "w-md-0-a"
	config := &unstructured.Unstructured{}
	config.SetGroupVersionKind(kubeadmConfigKind)
	config.SetNamespace(scaleKey.Namespace)
	config.SetName(machine.Spec.Bootstrap.ConfigRef.Name)
	requireNoError(t, unstructured.SetNestedStringSlice(config.Object, []string{replaced, next}, "spec", "joinConfiguration", "discovery", "bootstrapToken", "caCertHashes"))
	k8s := managementOf(copied, config)

	both, err := requireCAs(t.Context(), k8s, scaleKey, 2)
	requireNoError(t, err)
	if !slices.Equal(both, []string{replaced, next}) {
		t.Fatalf("the Secret holds %v, want %s and %s", both, replaced, next)
	}
	requireNoError(t, requirePinned(t.Context(), k8s, machine, both))
	requireFailure(t, requirePinned(t.Context(), k8s, machine, []string{next}), "joins with the hashes")
	requireFailure(t, requirePinned(t.Context(), managementOf(copied), machine, both), "not found")
	_, err = requireCAs(t.Context(), k8s, scaleKey, 1)
	requireFailure(t, err, "want 1")
	_, err = requireCAs(t.Context(), managementOf(), scaleKey, 1)
	requireFailure(t, err, "not found")
}

func TestARotationIsOverOnceItIsReadyAndCompleted(t *testing.T) {
	for _, c := range []struct {
		name, reason, failure string
		status                metav1.ConditionStatus
	}{
		{"completed", lodiav1alpha1.ReasonCompleted, "", metav1.ConditionTrue},
		{"under way", lodiav1alpha1.ReasonCompleting, "the Ready of CredentialRotation w-cluster-ca is", metav1.ConditionFalse},
		{"without a word", "", "is nil", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			rotation := &lodiav1alpha1.CredentialRotation{ObjectMeta: metav1.ObjectMeta{Namespace: scaleKey.Namespace, Name: rotationName(scaleKey.Name)}}
			if c.status != "" {
				rotation.Status.Conditions = []metav1.Condition{{Type: lodiav1alpha1.ConditionReady, Status: c.status, Reason: c.reason}}
			}
			requireFailure(t, requireRotated(t.Context(), managementOf(rotation), scaleKey), c.failure)
		})
	}
	requireFailure(t, requireRotated(t.Context(), managementOf(), scaleKey), "not found")
}

func TestTheLinksOfAClusterShowABreakThatIsOver(t *testing.T) {
	at := metav1.NewTime(time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC))
	later := metav1.NewTime(at.Add(time.Minute))
	links := func(probe, ready metav1.ConditionStatus, probed, readied metav1.Time) (snapshot, error) {
		cluster := &clusterv1.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: scaleKey.Namespace, Name: scaleKey.Name}}
		cluster.Status.Conditions = []metav1.Condition{{Type: clusterv1.ClusterRemoteConnectionProbeCondition, Status: probe, LastTransitionTime: probed}}
		node := workerNode("node-a", "docker:////a", corev1.ConditionStatus(ready))
		node.Status.Conditions[0].LastTransitionTime = readied
		return linksOf(t.Context(), managementOf(cluster), tenantOf(t, node), scaleKey, node.Name)
	}
	before, err := links(metav1.ConditionTrue, metav1.ConditionTrue, at, at)
	requireNoError(t, err)
	for _, c := range []struct {
		name            string
		probed, readied metav1.Time
		changes         string
	}{
		{"nothing broke", at, at, ""},
		{"Cluster API lost the tenant for a while", later, at, "Cluster w: the time of RemoteConnectionProbe changed"},
		{"a Node was not Ready for a while", at, later, "Node node-a: the time of Ready changed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			now, err := links(metav1.ConditionTrue, metav1.ConditionTrue, c.probed, c.readied)
			requireNoError(t, err)
			if changes := strings.Join(before.changesTo(now), "; "); (c.changes == "") != (changes == "") || !strings.Contains(changes, c.changes) {
				t.Errorf("the links changed by %q, want %q", changes, c.changes)
			}
		})
	}
	_, err = links(metav1.ConditionFalse, metav1.ConditionTrue, at, at)
	requireFailure(t, err, "RemoteConnectionProbe is")
	_, err = links(metav1.ConditionTrue, metav1.ConditionUnknown, at, at)
	requireFailure(t, err, "is not Ready")
}

func TestEachWorkerIsReplacedOnceTheListHasNoneFromBeforeTheEnd(t *testing.T) {
	const end, header = "2026-12-31T12:00:00Z", "NAME  MADE  PHASE\n"
	for _, c := range []struct{ name, end, list, failure string }{
		{"two new ones", end, header + "a  2026-12-31T12:00:00Z  Running\nb  2026-12-31T12:01:00Z  Running\n", ""},
		{"an old one beside them", end, header + "a  2026-12-31T12:00:30Z  Running\nb  2026-12-31T12:01:00Z  Running\nc  2026-12-31T11:00:00Z  Deleting\n", "3 Machines, want 2"},
		{"an old one", end, header + "a  2026-12-31T11:59:59Z  Running\nb  2026-12-31T12:01:00Z  Running\n", "made since " + end},
		{"one that has not joined", end, header + "a  2026-12-31T12:00:30Z  Running\nb  2026-12-31T12:01:00Z  Provisioned\n", "want each Machine Running"},
		{"no Machine", end, header, "0 Machines, want 2"},
		{"no end", "", header + "a  2026-12-31T12:00:30Z  Running\nb  2026-12-31T12:01:00Z  Running\n", "names no time of its end"},
	} {
		t.Run(c.name, func(t *testing.T) {
			requireFailure(t, requireReplaced(c.end, c.list, 2), c.failure)
		})
	}
}
