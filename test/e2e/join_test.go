// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e && !upgrade && !minor

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	clusterctl "sigs.k8s.io/cluster-api/cmd/clusterctl/client"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/e2e-framework/klient/decoder"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/features"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
	"go.lodia.io/cluster-api-provider-lodia/test/clusterctlproxy"
)

func TestAWorkerJoinsAClusterOfLodiasControlPlane(t *testing.T) {
	var (
		k8s     client.Client
		key     client.ObjectKey
		tenant  *tenantAccess
		machine *clusterv1.Machine
		node    *corev1.Node
		intact  snapshot
		second  *clusterv1.Machine
		deleted *clusterv1.Machine
		kept    *clusterv1.Machine
		settled snapshot
		refused time.Time
		before  map[string]float64
	)
	f := features.New("a worker joins a cluster of Lodia's control plane").
		Setup(func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			name, err := clusterName(cfg)
			if err != nil {
				t.Fatal(err)
			}
			key = client.ObjectKey{Namespace: namespace, Name: name}
			if k8s, err = newClient(cfg); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("the objects are applied, and the DevCluster, whose infrastructure the suite manages, is marked provisioned", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			var err error
			if before, err = providerRequests(ctx, cfg, k8s); err != nil {
				t.Fatal(err)
			}
			bounded, cancel := within(ctx, bounds.Apply)
			defer cancel()
			if err := applyTheCluster(bounded, cfg, k8s, key, treeTestdata, newestKubernetes); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("the Cluster reports ControlPlaneInitialized", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.Initialized, "ControlPlaneInitialized is True", func(ctx context.Context) error {
				return requireInitialized(ctx, k8s, key)
			})
			after, err := providerRequests(ctx, cfg, k8s)
			if err != nil {
				t.Fatal(err)
			}
			sent := map[string]float64{}
			var methods []string
			for _, method := range slices.Sorted(maps.Keys(after)) {
				sent[method] = after[method] - before[method]
				methods = append(methods, fmt.Sprintf("%s %.0f", method, sent[method]))
			}
			t.Logf("the provider sent %s from the creation of the Cluster until ControlPlaneInitialized", strings.Join(methods, ", "))
			if sent["PATCH"] < appliedObjects {
				t.Errorf("the provider sent %.0f PATCH requests until ControlPlaneInitialized, want at least %d, one for each object that it applies: nothing was measured", sent["PATCH"], appliedObjects)
			}
			if n := sent["GET"] + sent["PATCH"]; n > initializedRequests {
				t.Errorf("the provider sent %.0f GET and PATCH requests until ControlPlaneInitialized, want at most %d", n, initializedRequests)
			}
			return ctx
		}).
		Assess("the Cluster's endpoint is the one Lodia published", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.Endpoint, "Cluster.spec.controlPlaneEndpoint is the ControlPlane's status.endpoint.apiServer", func(ctx context.Context) error {
				cluster, cp := &clusterv1.Cluster{}, &lodiav1alpha1.ControlPlane{}
				if err := k8s.Get(ctx, key, cluster); err != nil {
					return err
				}
				if err := k8s.Get(ctx, key, cp); err != nil {
					return err
				}
				if cp.Status.Endpoint == (lodiav1alpha1.EndpointStatus{}) {
					return fmt.Errorf("the ControlPlane has no status.endpoint")
				}
				want := clusterv1.APIEndpoint{Host: cp.Status.Endpoint.APIServer.Host, Port: cp.Status.Endpoint.APIServer.Port}
				if cluster.Spec.ControlPlaneEndpoint != want {
					return fmt.Errorf("the Cluster's endpoint is %+v, the ControlPlane's %+v", cluster.Spec.ControlPlaneEndpoint, want)
				}
				return nil
			})
			return ctx
		}).
		Assess("the provider copied the kubeconfig of Cluster API's ComponentCredential and the CA's certificate, never its key, and owns both", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			lcp := &v1alpha1.LodiaControlPlane{}
			if err := k8s.Get(ctx, key, lcp); err != nil {
				t.Fatal(err)
			}
			if err := requireCopies(ctx, k8s, key, lcp); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("kindnet, from the management node's own manifest, is applied in the tenant", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			tenant = openTenant(ctx, t, k8s, key, tenantRequestTimeout)
			rendered, err := kindnetOf(ctx, cfg, k8s, key)
			if err != nil {
				t.Fatal(err)
			}
			until(ctx, t, bounds.Kindnet, "kindnet is applied", func(ctx context.Context) error {
				return decoder.DecodeEach(ctx, bytes.NewReader(rendered), ignoreExisting(decoder.CreateHandler(tenant.resources)))
			})
			return ctx
		}).
		Assess("the tenant knows the user of the copied kubeconfig as Cluster API's own ServiceAccount", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := requireIdentity(ctx, tenant); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("the Machine is Running with a nodeRef, and Lodia reported the version the MachineSet's preflight reads", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.Running, "the Machine is Running with a nodeRef", func(ctx context.Context) error {
				workers, err := runningWorkers(ctx, k8s, key, 1)
				if err != nil {
					return err
				}
				machine = &workers[0]
				return nil
			})
			lcp := &v1alpha1.LodiaControlPlane{}
			if err := k8s.Get(ctx, key, lcp); err != nil {
				t.Fatal(err)
			}
			if len(lcp.Status.Versions) == 0 || lcp.Status.Versions[0].Version != lcp.Spec.Version {
				t.Fatalf("LodiaControlPlane.status.versions is %+v, want %s", lcp.Status.Versions, lcp.Spec.Version)
			}
			return ctx
		}).
		Assess("the Node carries the DevMachine's providerID, has no uninitialized taint and is Ready", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.Ready, "Node "+machine.Status.NodeRef.Name+" has the providerID, no uninitialized taint, and is Ready", func(ctx context.Context) error {
				joined, err := requireJoined(ctx, k8s, tenant, machine)
				if err != nil {
					return err
				}
				node = joined
				return nil
			})
			return ctx
		}).
		Assess("the worker holds the file that the join rendered from a template of the control plane's version", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			lcp := &v1alpha1.LodiaControlPlane{}
			if err := k8s.Get(ctx, key, lcp); err != nil {
				t.Fatal(err)
			}
			containers, err := clusterContainers(ctx, key.Name)
			if err != nil {
				t.Fatal(err)
			}
			if len(containers) != 1 {
				t.Fatalf("%d containers are labelled for the Cluster, want the worker's alone: %v", len(containers), containers)
			}
			out, err := docker(ctx, "exec", containers[0], "cat", templatedFile)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(out); got != lcp.Spec.Version {
				t.Fatalf("%s holds %q, want the control plane's version %q", templatedFile, got, lcp.Spec.Version)
			}
			return ctx
		}).
		Assess("the konnectivity agent is ready on the Node", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.Konnectivity, "the konnectivity agent is ready", func(ctx context.Context) error {
				return requireAgents(ctx, tenant, 1)
			})
			return ctx
		}).
		Assess("a pod runs on the Node, and its logs are readable through the tenant's API server", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			web := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Namespace: metav1.NamespaceDefault, Name: "web"},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{agnhostContainer("web")}},
			}
			if err := tenant.client.Create(ctx, web); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, bounds.Pod, "pod web runs on Node "+node.Name+" and its logs are readable", func(ctx context.Context) error {
				if err := tenant.client.Get(ctx, client.ObjectKeyFromObject(web), web); err != nil {
					return err
				}
				if web.Spec.NodeName != node.Name {
					return fmt.Errorf("pod web is scheduled to %q", web.Spec.NodeName)
				}
				if err := running(web); err != nil {
					return err
				}
				return requireLogs(ctx, tenant, web)
			})
			return ctx
		}).
		Assess("the Cluster is Available", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.Available, "Available is True", func(ctx context.Context) error {
				return requireAvailable(ctx, k8s, key)
			})
			return ctx
		}).
		Assess("the provider's policies, as clusterctl installed them, refuse a delete of the LodiaControlPlanes' CRD that nobody confirmed, and one of the LodiaControlPlane while its Cluster lives", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := errors.Join(requireTheCRDGuarded(ctx, k8s), requireTheControlPlaneGuarded(ctx, k8s, key)); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("clusterctl's move waits for the block-move annotation of the LodiaControlPlane, and is ended there", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			c, err := newClusterctl(ctx, cfg, filepath.Join(repositoryDir(cfg), clusterctlConfigFile))
			if err != nil {
				t.Fatal(err)
			}
			bounded, cancel := within(ctx, bounds.Move)
			defer cancel()
			options := clusterctl.MoveOptions{FromKubeconfig: clusterctlproxy.Kubeconfig, ToKubeconfig: clusterctlproxy.Kubeconfig, Namespace: key.Namespace}
			if err := clusterctlproxy.MoveUntilBlocked(bounded, c, options, "LodiaControlPlane", key.Name); err != nil {
				t.Fatal(errors.Join(err, context.Cause(bounded)))
			}
			return ctx
		}).
		Assess("once both controllers report the pause and the Cluster is unpaused, Paused is False on both and the Cluster's Available is recomputed", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := requireUnpaused(ctx, k8s, key, bounds.Unpaused, 2*time.Second); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("a Deployment of one replica runs on the only worker", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := tenant.client.Create(ctx, workload()); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, bounds.Deployed, "the pod of Deployment "+workloadName+" runs on Node "+node.Name, func(ctx context.Context) error {
				_, err := requirePodOn(ctx, tenant, node.Name)
				return err
			})
			return ctx
		}).
		Assess("once the ComponentCredential is deleted, the provider makes it again, the copy holds a new token, and the tenant refuses the old one", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := k8s.Delete(ctx, &lodiav1alpha1.ComponentCredential{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: credentialName(key.Name)}}); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, bounds.Reissued, "the copy holds a new token, and the old one is refused", func(ctx context.Context) error {
				reissued, err := requireReissued(ctx, k8s, key, tenant)
				if err != nil {
					return err
				}
				tenant, refused = reissued, time.Now()
				return nil
			})
			return ctx
		}).
		Assess("a LodiaControlPlane that is deleted alone while the policy is away, in the foreground, waits with DeletionNotConfirmed", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			var err error
			if intact, err = runningOf(ctx, k8s, key); err != nil {
				t.Fatal(err)
			}
			bounded, cancel := within(ctx, bounds.DeletedAlone)
			defer cancel()
			if err := deleteAlone(bounded, k8s, key, time.Second, client.PropagationPolicy(metav1.DeletePropagationForeground)); err != nil {
				t.Fatal(errors.Join(err, context.Cause(bounded)))
			}
			until(ctx, t, bounds.Unconfirmed, "the LodiaControlPlane waits, and its ControlPlane is left alone", func(ctx context.Context) error {
				return requireUnconfirmed(ctx, k8s, key)
			})
			return ctx
		}).
		Assess("the commands of docs/delete.md, started over halfway and again after a second delete, hand the ControlPlane over to a new LodiaControlPlane that kubectl apply can still change, and no pod of it restarts", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			management, err := kindCluster(cfg.KubeconfigFile())
			if err != nil {
				t.Fatal(err)
			}
			commands, err := handoverOf(key)
			if err != nil {
				t.Fatal(err)
			}
			run := func(ctx context.Context, blocks ...string) error {
				for _, block := range blocks {
					if _, err := docker(ctx, "exec", "--env", "KUBECONFIG=/etc/kubernetes/admin.conf", "--workdir", "/root", management+"-control-plane", "sh", "-c", block); err != nil {
						return err
					}
				}
				return nil
			}
			lcp := &v1alpha1.LodiaControlPlane{}
			if err := k8s.Get(ctx, key, lcp); err != nil {
				t.Fatal(err)
			}
			manifest, err := json.Marshal(map[string]any{
				"apiVersion": v1alpha1.GroupVersion.String(), "kind": "LodiaControlPlane",
				"metadata": map[string]string{"namespace": key.Namespace, "name": key.Name}, "spec": lcp.Spec,
			})
			if err != nil {
				t.Fatal(err)
			}
			apply := "kubectl apply -f - <<'EOF'\n" + string(manifest) + "\nEOF"
			if err := whilePaused(ctx, k8s, key, bounds.HandedOver, 2*time.Second, func(ctx context.Context) error {
				if err := run(ctx, apply, commands.save, commands.release); err != nil {
					return err
				}
				for _, done := range []string{commands.save, commands.release} {
					switch err := run(ctx, done); {
					case err == nil:
						return fmt.Errorf("these commands pass although the LodiaControlPlane is gone:\n%s", done)
					case !strings.Contains(err.Error(), "(NotFound)"):
						return err
					}
				}
				if err := run(ctx, commands.create); err != nil {
					return err
				}
				if err := deleteAlone(ctx, k8s, key, time.Second); err != nil {
					return err
				}
				if err := run(ctx, commands.save, commands.release, commands.create); err != nil {
					return err
				}
				if err := pollUntil(ctx, time.Second, func(ctx context.Context) error { return run(ctx, commands.unpause) }); err != nil {
					return err
				}
				return run(ctx, apply)
			}); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, bounds.TakenOver, "the new LodiaControlPlane has a credential and copies of its own", func(ctx context.Context) error {
				lcp := &v1alpha1.LodiaControlPlane{}
				if err := k8s.Get(ctx, key, lcp); err != nil {
					return err
				}
				if err := requireCopies(ctx, k8s, key, lcp); err != nil {
					return err
				}
				reissued, err := requireReissued(ctx, k8s, key, tenant)
				if err != nil {
					return err
				}
				tenant, refused = reissued, time.Now()
				return nil
			})
			now, err := runningOf(ctx, k8s, key)
			if err != nil {
				t.Fatal(err)
			}
			if changes := intact.changesTo(now); len(changes) > 0 {
				t.Fatalf("since the delete the control plane has changed: %s", strings.Join(changes, "; "))
			}
			return ctx
		}).
		Assess("scaled to 2, the second Machine is Running with a nodeRef", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := scaleWorkers(ctx, k8s, key, 2); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, bounds.ScaleUp, "the second Machine is Running with a nodeRef", func(ctx context.Context) error {
				workers, err := runningWorkers(ctx, k8s, key, 2)
				if err != nil {
					return err
				}
				other, err := otherThan(machine, workers)
				if err != nil {
					return err
				}
				second = other
				return nil
			})
			return ctx
		}).
		Assess("the second Node carries the DevMachine's providerID, has no uninitialized taint and is Ready", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.ScaleReady, "Node "+second.Status.NodeRef.Name+" has the providerID, no uninitialized taint, and is Ready", func(ctx context.Context) error {
				_, err := requireJoined(ctx, k8s, tenant, second)
				return err
			})
			return ctx
		}).
		Assess("the konnectivity agents are ready on both Nodes", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.ScaleAgents, "the konnectivity agents are ready on both Nodes", func(ctx context.Context) error {
				return requireAgents(ctx, tenant, 2)
			})
			return ctx
		}).
		Assess("Cluster API reaches the tenant with the new token: RemoteConnectionProbe is True when a connection lost with the old one would show", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.Reconnected, "RemoteConnectionProbe is True", func(ctx context.Context) error {
				return requireReconnected(ctx, k8s, key, refused)
			})
			return ctx
		}).
		Assess("scaled back to 1, the Machine that hosts the Deployment's pod is drained and gone with its DevMachine and its Node, and the other stays", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			reopened, err := reopenTenant(ctx, k8s, key)
			if err != nil {
				t.Fatal(err)
			}
			tenant = reopened
			t.Logf("the tenant's API server %s accepts the credential of %s as the provider holds it now", tenant.cfg.Host, secret.Name(key.Name, secret.Kubeconfig))
			pod, err := workloadPod(ctx, tenant)
			if err != nil {
				t.Fatal(err)
			}
			workers, err := runningWorkers(ctx, k8s, key, 2)
			if err != nil {
				t.Fatal(err)
			}
			if deleted, err = machineOn(workers, pod.Spec.NodeName); err != nil {
				t.Fatal(err)
			}
			if kept, err = otherThan(deleted, workers); err != nil {
				t.Fatal(err)
			}
			if err := markForDeletion(ctx, k8s, deleted); err != nil {
				t.Fatal(err)
			}
			if err := scaleWorkers(ctx, k8s, key, 1); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, bounds.ScaleDown, "Machine "+deleted.Name+" is gone, drained, with its DevMachine and its Node, and Machine "+kept.Name+" stays", func(ctx context.Context) error {
				return requireScaledDown(ctx, k8s, tenant, key, deleted, kept)
			})
			return ctx
		}).
		Assess("the Deployment's pod runs on the Node that stays, and its logs are readable through the tenant's API server", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.Rescheduled, "the pod of Deployment "+workloadName+" runs on Node "+kept.Status.NodeRef.Name+" and its logs are readable", func(ctx context.Context) error {
				pod, err := requirePodOn(ctx, tenant, kept.Status.NodeRef.Name)
				if err != nil {
					return err
				}
				return requireLogs(ctx, tenant, pod)
			})
			return ctx
		}).
		Assess("every object of the namespace has the owners that its kind wants, Lodia's ControlPlane, the ComponentCredential and the two copied Secrets among them", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.Owners, "every object has the owners that its kind wants", func(ctx context.Context) error {
				return requireOwners(ctx, k8s, key)
			})
			return ctx
		}).
		Assess("with the Cluster paused, the owner references of the LodiaControlPlane and of Cluster API's objects are removed, and once it is unpaused they are back", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := whilePaused(ctx, k8s, key, bounds.OwnersPaused, 2*time.Second, func(ctx context.Context) error {
				return removeOwnerReferences(ctx, k8s, key.Namespace)
			}); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, bounds.OwnersRestored, "every object has the owners that its kind wants again", func(ctx context.Context) error {
				return requireOwners(ctx, k8s, key)
			})
			return ctx
		}).
		Assess("every object of the namespace holds exactly the finalizers that its kind wants, those of Lodia and of etcd-druid among them", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, bounds.Finalizers, "every object holds the finalizers that its kind wants", func(ctx context.Context) error {
				return requireFinalizers(ctx, k8s, key)
			})
			return ctx
		}).
		Assess("with the Cluster paused, the finalizers of the LodiaControlPlane and of Cluster API's objects are removed, and once it is unpaused they are back", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := whilePaused(ctx, k8s, key, bounds.FinalizersPaused, 2*time.Second, func(ctx context.Context) error {
				return removeFinalizers(ctx, k8s, key.Namespace)
			}); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, bounds.FinalizersRestored, "every object holds the finalizers that its kind wants again", func(ctx context.Context) error {
				return requireFinalizers(ctx, k8s, key)
			})
			return ctx
		}).
		Assess("the resourceVersions of the namespace's objects stop changing", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			var err error
			if settled, err = settle(ctx, k8s, key.Namespace, bounds.Settled, settleInterval); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("and stay as they are for the whole window, but for what Lodia and etcd-druid write", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := hold(ctx, k8s, key.Namespace, bounds.Stable, holdInterval, settled); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("deleting the Cluster removes the LodiaControlPlane, the ControlPlane, the ComponentCredential, the etcd claim, the copied Secrets and the worker's container", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			owned, err := deleteTheCluster(ctx, k8s, key, 1)
			if err != nil {
				t.Fatal(err)
			}
			until(ctx, t, bounds.Deleted, "everything the Cluster made is gone", func(ctx context.Context) error {
				return requireGone(ctx, k8s, key, owned)
			})
			return ctx
		}).
		Teardown(func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if t.Failed() {
				dump(ctx, cfg)
			}
			return ctx
		}).
		Feature()
	testenv.Test(t, f)
}

const (
	initializedRequests = 60
	appliedObjects      = 4
)

func providerRequests(ctx context.Context, cfg *envconf.Config, k8s client.Reader) (map[string]float64, error) {
	bounded, cancel := within(ctx, clientRequestTimeout)
	defer cancel()
	pods := &corev1.PodList{}
	if err := k8s.List(bounded, pods, client.InNamespace(providerNamespace), client.MatchingLabels{"control-plane": "controller-manager"}); err != nil {
		return nil, fmt.Errorf("list the provider's pods: %w", endedBy(bounded, err))
	}
	if len(pods.Items) != 1 {
		return nil, fmt.Errorf("%d pods of the provider's manager, want 1", len(pods.Items))
	}
	clientset, err := kubernetes.NewForConfig(cfg.Client().RESTConfig())
	if err != nil {
		return nil, err
	}
	raw, err := clientset.CoreV1().Pods(providerNamespace).ProxyGet("http", pods.Items[0].Name, "8443", "metrics", nil).DoRaw(bounded)
	if err != nil {
		return nil, fmt.Errorf("read the provider's metrics: %w", endedBy(bounded, err))
	}
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("parse the provider's metrics: %w", err)
	}
	counts := map[string]float64{}
	for _, m := range families["rest_client_requests_total"].GetMetric() {
		for _, l := range m.GetLabel() {
			if l.GetName() == "method" {
				counts[l.GetValue()] += m.GetCounter().GetValue()
			}
		}
	}
	return counts, nil
}
