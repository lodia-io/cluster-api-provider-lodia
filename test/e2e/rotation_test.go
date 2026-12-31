// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e && rotation

package e2e

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/e2e-framework/klient/decoder"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/features"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

type rotationBoundSet struct {
	Apply, Initialized, Kindnet, Running, Ready, Linked, Rotating, JoinedMeanwhile, ReadyMeanwhile, Rotated, Copied, Reissued, Replaced, Reconnected, Deleted time.Duration
}

var rotationBounds = rotationBoundSet{
	Apply:           time.Minute,
	Initialized:     4 * time.Minute,
	Kindnet:         time.Minute,
	Running:         3 * time.Minute,
	Ready:           3 * time.Minute,
	Linked:          time.Minute,
	Rotating:        3 * time.Minute,
	JoinedMeanwhile: 3 * time.Minute,
	ReadyMeanwhile:  3 * time.Minute,
	Rotated:         30 * time.Minute,
	Copied:          time.Minute,
	Reissued:        2 * time.Minute,
	Replaced:        12 * time.Minute,
	Reconnected:     3 * time.Minute,
	Deleted:         3 * time.Minute,
}

func TestARotationOfTheClusterCAKeepsTheWorkersAndThePagesEditReplacesThem(t *testing.T) {
	var (
		k8s        client.Client
		key        client.ObjectKey
		management string
		commands   *rotationCommands
		tenant     *tenantAccess
		first      *clusterv1.Machine
		second     *clusterv1.Machine
		links      snapshot
		replaced   []string
		rotating   []string
		next       []string
		refused    time.Time
		owned      []client.Object
	)
	copies := func(ctx context.Context) error {
		lcp := &v1alpha1.LodiaControlPlane{}
		if err := k8s.Get(ctx, key, lcp); err != nil {
			return err
		}
		return requireCopies(ctx, k8s, key, lcp)
	}
	f := features.New("a rotation of the cluster CA keeps the workers, and the edit of docs/rotate-cluster-ca.md replaces them").
		Setup(func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			name, err := clusterName(cfg)
			if err != nil {
				t.Fatal(err)
			}
			key = client.ObjectKey{Namespace: namespace, Name: name}
			if k8s, err = newClient(cfg); err != nil {
				t.Fatal(err)
			}
			if management, err = kindCluster(cfg.KubeconfigFile()); err != nil {
				t.Fatal(err)
			}
			if commands, err = rotationOf(key); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("the objects are applied, and the DevCluster, whose infrastructure the suite manages, is marked provisioned", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			bounded, cancel := within(ctx, rotationBounds.Apply)
			defer cancel()
			if err := applyTheCluster(bounded, cfg, k8s, key, treeTestdata, newestKubernetes); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("the Cluster reports ControlPlaneInitialized", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, rotationBounds.Initialized, "ControlPlaneInitialized is True", func(ctx context.Context) error {
				return requireInitialized(ctx, k8s, key)
			})
			return ctx
		}).
		Assess("kindnet, from the management node's own manifest, is applied in the tenant", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			tenant = openTenant(ctx, t, k8s, key, tenantRequestTimeout)
			rendered, err := kindnetOf(ctx, cfg, k8s, key)
			if err != nil {
				t.Fatal(err)
			}
			until(ctx, t, rotationBounds.Kindnet, "kindnet is applied", func(ctx context.Context) error {
				return decoder.DecodeEach(ctx, bytes.NewReader(rendered), ignoreExisting(decoder.CreateHandler(tenant.resources)))
			})
			return ctx
		}).
		Assess("a worker joins before the rotation", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, rotationBounds.Running, "the Machine is Running with a nodeRef", func(ctx context.Context) error {
				workers, err := runningWorkers(ctx, k8s, key, 1)
				if err != nil {
					return err
				}
				first = &workers[0]
				return nil
			})
			until(ctx, t, rotationBounds.Ready, "Node "+first.Status.NodeRef.Name+" is Ready", func(ctx context.Context) error {
				_, err := requireJoined(ctx, k8s, tenant, first)
				return err
			})
			until(ctx, t, rotationBounds.Linked, "Cluster API reaches the tenant, and <cluster>-ca holds the one CA that the worker pinned", func(ctx context.Context) error {
				var err error
				if links, err = linksOf(ctx, k8s, tenant, key, first.Status.NodeRef.Name); err != nil {
					return err
				}
				if replaced, err = requireCAs(ctx, k8s, key, 1); err != nil {
					return err
				}
				return requirePinned(ctx, k8s, first, replaced)
			})
			return ctx
		}).
		Assess("the page's CredentialRotation is created, and both copies hold the old CA and the new one", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			for _, block := range []string{commands.save, commands.create} {
				if _, err := onKindsNode(ctx, management, block); err != nil {
					t.Fatal(err)
				}
			}
			until(ctx, t, rotationBounds.Rotating, "<cluster>-ca holds two CAs", func(ctx context.Context) error {
				var err error
				if rotating, err = requireCAs(ctx, k8s, key, 2); err != nil {
					return err
				}
				return copies(ctx)
			})
			if !slices.Contains(rotating, replaced[0]) {
				t.Fatalf("the copy holds %v, and not the CA that the Node trusts, %s", rotating, replaced[0])
			}
			return ctx
		}).
		Assess("a worker that is made during the rotation pins both CAs and joins", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := scaleWorkers(ctx, k8s, key, 2); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, rotationBounds.JoinedMeanwhile, "both Machines are Running with a nodeRef", func(ctx context.Context) error {
				workers, err := runningWorkers(ctx, k8s, key, 2)
				if err != nil {
					return err
				}
				second, err = otherThan(first, workers)
				return err
			})
			if err := requirePinned(ctx, k8s, second, rotating); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, rotationBounds.ReadyMeanwhile, "Node "+second.Status.NodeRef.Name+" is Ready", func(ctx context.Context) error {
				if _, err := requireJoined(ctx, k8s, tenant, second); err != nil {
					return err
				}
				joined, err := linksOf(ctx, k8s, tenant, key, second.Status.NodeRef.Name)
				if err != nil {
					return err
				}
				links["Node "+second.Status.NodeRef.Name] = joined["Node "+second.Status.NodeRef.Name]
				return nil
			})
			return ctx
		}).
		Assess("the rotation ends with the new CA alone in both copies, and each Node stayed Ready and Cluster API connected", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, rotationBounds.Rotated, "the CredentialRotation is Completed", func(ctx context.Context) error {
				_, err := onKindsNode(ctx, management, strings.Replace(commands.wait, "--timeout=1h", "--timeout=20s", 1))
				return err
			})
			until(ctx, t, rotationBounds.Copied, "<cluster>-ca holds one CA", func(ctx context.Context) error {
				var err error
				if next, err = requireCAs(ctx, k8s, key, 1); err != nil {
					return err
				}
				return copies(ctx)
			})
			if next[0] == replaced[0] || !slices.Contains(rotating, next[0]) {
				t.Fatalf("the copy holds %s, want the new one of %v", next[0], rotating)
			}
			now, err := linksOf(ctx, k8s, tenant, key, first.Status.NodeRef.Name, second.Status.NodeRef.Name)
			if err != nil {
				t.Fatal(err)
			}
			if changes := links.changesTo(now); len(changes) > 0 {
				t.Fatalf("since before the rotation: %s", strings.Join(changes, "; "))
			}
			return ctx
		}).
		Assess("the page's command gives Cluster API a new token, and the old one is refused", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if _, err := onKindsNode(ctx, management, commands.reissue); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, rotationBounds.Reissued, "the copy holds a new token, and the old one is refused", func(ctx context.Context) error {
				reissued, err := requireReissued(ctx, k8s, key, tenant)
				if err != nil {
					return err
				}
				tenant, refused = reissued, time.Now()
				return nil
			})
			if trusted, err := caHashes(tenant.cfg.CAData); err != nil || !slices.Equal(trusted, next) {
				t.Fatalf("the kubeconfig that Cluster API connects with trusts %v, %v, want the new CA alone, %v", trusted, err, next)
			}
			return ctx
		}).
		Assess("the page's edit replaces both workers, and each new one trusts the new CA alone", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			out, err := onKindsNode(ctx, management, commands.replace)
			if err != nil {
				t.Fatal(err)
			}
			end, _, _ := strings.Cut(out, "\n")
			until(ctx, t, rotationBounds.Replaced, "the page's list has two Machines, both Running and made since "+end, func(ctx context.Context) error {
				list, err := onKindsNode(ctx, management, commands.list)
				if err != nil {
					return err
				}
				if err := requireReplaced(end, list, 2); err != nil {
					return err
				}
				workers, err := runningWorkers(ctx, k8s, key, 2)
				if err != nil {
					return err
				}
				for i := range workers {
					if _, err := requireJoined(ctx, k8s, tenant, &workers[i]); err != nil {
						return err
					}
					if err := requirePinned(ctx, k8s, &workers[i], next); err != nil {
						return err
					}
				}
				return nil
			})
			nodes := &corev1.NodeList{}
			if err := tenant.client.List(ctx, nodes); err != nil {
				t.Fatal(err)
			}
			containers, err := clusterContainers(ctx, key.Name)
			if err != nil {
				t.Fatal(err)
			}
			if len(nodes.Items) != 2 || len(containers) != 2 {
				t.Fatalf("%d Nodes and %d containers, want the 2 of the new workers", len(nodes.Items), len(containers))
			}
			for _, container := range containers {
				bundle, err := docker(ctx, "exec", container, "cat", "/etc/kubernetes/pki/ca.crt")
				if err != nil {
					t.Fatal(err)
				}
				if trusted, err := caHashes([]byte(bundle)); err != nil || !slices.Equal(trusted, next) {
					t.Errorf("the worker %s trusts %v, %v, want %v", container, trusted, err, next)
				}
			}
			return ctx
		}).
		Assess("Cluster API reaches the tenant with the new token and the new CA: RemoteConnectionProbe is True when a connection lost with the old one would show", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			until(ctx, t, rotationBounds.Reconnected, "RemoteConnectionProbe is True", func(ctx context.Context) error {
				return requireReconnected(ctx, k8s, key, refused)
			})
			return ctx
		}).
		Assess("deleting the Cluster removes what it made and both workers' containers", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			var err error
			if owned, err = deleteTheCluster(ctx, k8s, key, 2); err != nil {
				t.Fatal(err)
			}
			until(ctx, t, rotationBounds.Deleted, "everything the Cluster made is gone", func(ctx context.Context) error {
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
