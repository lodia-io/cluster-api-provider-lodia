// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/go-logr/logr/funcr"
	appsv1 "k8s.io/api/apps/v1"
	clusterctlv1 "sigs.k8s.io/cluster-api/cmd/clusterctl/api/v1alpha3"
	clusterctl "sigs.k8s.io/cluster-api/cmd/clusterctl/client"
	"sigs.k8s.io/cluster-api/cmd/clusterctl/client/yamlprocessor"
	logf "sigs.k8s.io/cluster-api/cmd/clusterctl/log"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/e2e-framework/klient/decoder"
	"sigs.k8s.io/e2e-framework/klient/k8s"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/third_party/helm"

	"go.lodia.io/cluster-api-provider-lodia/test/clusterctlproxy"
	"go.lodia.io/cluster-api-provider-lodia/test/pin"
)

const lodiaRelease = "lodia"

type release struct {
	url    string
	sha256 string
	images map[string]string
}

var (
	certManager = release{
		url:    "https://github.com/cert-manager/cert-manager/releases/download/v1.21.3/cert-manager.yaml",
		sha256: "c04a51295adda2b1a775146751f973e787190778c7f35180861d9678876e5c74",
		images: map[string]string{
			"quay.io/jetstack/cert-manager-cainjector:v1.21.3": "sha256:083d0e906f8eb44e255fe4ff817ae54e49f9ed82e22f1011bb4e9e4f4b8a641f",
			"quay.io/jetstack/cert-manager-controller:v1.21.3": "sha256:9f4f96a33c7774cef24466fcd85031997531a03a8d117f151126baa8d1290dcc",
			"quay.io/jetstack/cert-manager-webhook:v1.21.3":    "sha256:055ac8e9de6a0ba6763794838fe38944acc650f68ebe1b01dd8be079e580f458",
		},
	}
	clusterAPI = release{
		url:    "https://github.com/kubernetes-sigs/cluster-api/releases/download/v1.15.0/core-components.yaml",
		sha256: "fe6bc7720ec035bfd3ce5a3daa156e4a9a28a47721856ca6a190a6edadb30a5b",
		images: map[string]string{
			"registry.k8s.io/cluster-api/cluster-api-controller:v1.15.0": "sha256:7cc145bbe00821bee6a710e29289bedf8f0dc567d2a2f4b57cc292bd81f181db",
		},
	}
	kubeadmBootstrap = release{
		url:    "https://github.com/kubernetes-sigs/cluster-api/releases/download/v1.15.0/bootstrap-components.yaml",
		sha256: "6ff55d1c56f0f1fafdcfebbef129209adf52e345cd1c118740808c3215986bf4",
		images: map[string]string{
			"registry.k8s.io/cluster-api/kubeadm-bootstrap-controller:v1.15.0": "sha256:e8c30db6bb4d097a6be3fe22020205ff6d57b96576ce16038a6eb1a4c20675a3",
		},
	}
	clusterAPIMetadata = release{
		url:    "https://github.com/kubernetes-sigs/cluster-api/releases/download/v1.15.0/metadata.yaml",
		sha256: "82a36f78f0e16b547b23de41e2bceb0e8349de5188ec9eb5f7780b5d8cb5177d",
	}
	clusterAPIDocker = release{
		url:    "https://github.com/kubernetes-sigs/cluster-api/releases/download/v1.15.0/infrastructure-components-development.yaml",
		sha256: "584366166f68fd1d01d6f05062a24dd6efd24bd1acc4666b135f750d3252236c",
		images: map[string]string{
			"gcr.io/k8s-staging-cluster-api/capd-manager:v1.15.0": "sha256:75d7f3133353c97d6e4d1b5f1b4ebce8ec6a6e6cce1c7854d79e1ff2c2f7076e",
		},
	}
)

func (r release) fetch(ctx context.Context, dir string) ([]byte, error) {
	return pin.Fetch(ctx, dir, r.url, r.sha256)
}

func (r release) version() string {
	return path.Base(path.Dir(r.url))
}

func (r release) unrendered(ctx context.Context, dir string) ([]byte, error) {
	raw, err := r.fetch(ctx, dir)
	if err != nil {
		return nil, err
	}
	pinned, err := requireDigests(raw, r.images)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", r.url, err)
	}
	return pinned, nil
}

func ignoreExisting(create decoder.HandlerFunc) decoder.HandlerFunc {
	return func(ctx context.Context, obj k8s.Object) error {
		return client.IgnoreAlreadyExists(create(ctx, obj))
	}
}

func apply(ctx context.Context, cfg *envconf.Config, manifest []byte) error {
	c, err := newClient(cfg)
	if err != nil {
		return err
	}
	return decoder.DecodeEach(ctx, bytes.NewReader(manifest), createWhenWebhooksAnswer(c, time.Minute, 2*time.Second))
}

func installCertManager(ctx context.Context, cfg *envconf.Config) error {
	raw, err := certManager.fetch(ctx, workDir(cfg))
	if err != nil {
		return err
	}
	rendered, err := yamlprocessor.NewSimpleProcessor().Process(raw, func(name string) (string, error) {
		return "", fmt.Errorf("%s is not set", name)
	})
	if err != nil {
		return fmt.Errorf("render %s: %w", certManager.url, err)
	}
	manifest, err := requireDigests(rendered, certManager.images)
	if err != nil {
		return fmt.Errorf("%s: %w", certManager.url, err)
	}
	if err := apply(ctx, cfg, manifest); err != nil {
		return fmt.Errorf("apply %s: %w", certManager.url, err)
	}
	c, err := newClient(cfg)
	if err != nil {
		return err
	}
	return deploymentsAvailable(ctx, c, "cert-manager", 2*time.Minute, 2*time.Second, "cert-manager", "cert-manager-cainjector", "cert-manager-webhook")
}

func installLodia(ctx context.Context, cfg *envconf.Config) error {
	lodia := filepath.Join(root, "work", "lodia")
	chart := filepath.Join(lodia, "charts", "lodia")
	version, err := lodiaVersion(ctx, lodia)
	if err != nil {
		return err
	}
	args := []string{"--install", "--create-namespace"}
	for _, build := range []struct{ values, command string }{{"image", "./cmd/lodia"}, {"signerImage", "./cmd/lodia-signer"}, {"execImage", "./cmd/lodia-exec"}} {
		out, err := ko(ctx, cfg, lodia, []string{"VERSION=" + version}, build.command)
		if err != nil {
			return err
		}
		named, err := reference.ParseNamed(strings.TrimSpace(string(out)))
		if err != nil {
			return err
		}
		image, ok := named.(reference.NamedTagged)
		if !ok {
			return fmt.Errorf("ko named %s without a tag", named)
		}
		args = append(args, "--set", build.values+".repository="+image.Name(), "--set", build.values+".tag="+image.Tag())
	}
	if out, err := exec.CommandContext(ctx, "helm", "dependency", "build", chart, "--kubeconfig", cfg.KubeconfigFile()).CombinedOutput(); err != nil {
		return fmt.Errorf("build the chart's dependencies: %w\n%s", err, out)
	}
	err = helm.New(cfg.KubeconfigFile()).RunUpgrade(
		helm.WithName(lodiaRelease), helm.WithChart(chart), helm.WithNamespace(lodiaNamespace), helm.WithContext(ctx),
		helm.WithArgs(args...), helm.WithWait(), helm.WithTimeout("5m"))
	if err != nil {
		return fmt.Errorf("install the chart: %w", err)
	}
	return nil
}

const (
	kubeadmBootstrapNamespace = "capi-kubeadm-bootstrap-system"
	kubeadmBootstrapAccount   = "capi-kubeadm-bootstrap-manager"
)

func installProviders(ctx context.Context, cfg *envconf.Config) error {
	dir := workDir(cfg)
	metadata, err := clusterAPIMetadata.fetch(ctx, dir)
	if err != nil {
		return err
	}
	var providers []clusterctlProvider
	for _, p := range []struct {
		name string
		kind clusterctlv1.ProviderType
		from release
	}{
		{"cluster-api", clusterctlv1.CoreProviderType, clusterAPI},
		{"kubeadm", clusterctlv1.BootstrapProviderType, kubeadmBootstrap},
		{"docker", clusterctlv1.InfrastructureProviderType, clusterAPIDocker},
	} {
		components, err := p.from.unrendered(ctx, dir)
		if err != nil {
			return err
		}
		providers = append(providers, clusterctlProvider{p.name, p.kind, p.from.version(), components, metadata})
	}
	lodia, installed, err := lodiaProviders(ctx, cfg)
	if err != nil {
		return err
	}
	providers = append(providers, lodia...)
	var components [][]byte
	for _, p := range providers {
		components = append(components, p.components)
	}
	if err := requireNoClusterctlSettingsInEnvironment(os.Environ(), components...); err != nil {
		return err
	}
	configPath, err := writeRepository(repositoryDir(cfg), providers, map[string]string{
		"LODIA_KUBEADM_BOOTSTRAP_SA_NAMESPACE": kubeadmBootstrapNamespace,
		"LODIA_KUBEADM_BOOTSTRAP_SA_NAME":      kubeadmBootstrapAccount,
		"CAPI_INSECURE_DIAGNOSTICS":            "true",
	})
	if err != nil {
		return err
	}
	logf.SetLogger(funcr.New(func(prefix, args string) { fmt.Println("clusterctl:", prefix, args) }, funcr.Options{Verbosity: 1}))
	c, err := newClusterctl(ctx, cfg, configPath)
	if err != nil {
		return err
	}
	if _, err := c.Init(ctx, clusterctl.InitOptions{
		CoreProvider:            "cluster-api",
		BootstrapProviders:      []string{"kubeadm"},
		InfrastructureProviders: []string{"docker"},
		ControlPlaneProviders:   []string{installed},
		WaitProviders:           true,
		WaitProviderTimeout:     providerWait,
	}); err != nil {
		return fmt.Errorf("clusterctl init: %w", err)
	}
	if err := requireTheKubeadmBootstrapGrant(ctx, cfg); err != nil {
		return err
	}
	return waitUntilTheProviderMayWrite(ctx, cfg)
}

func repositoryDir(cfg *envconf.Config) string {
	return filepath.Join(workDir(cfg), "repository")
}

func lodiaProvider(ctx context.Context, cfg *envconf.Config) (clusterctlProvider, error) {
	metadata, err := os.ReadFile(filepath.Join(root, "metadata.yaml"))
	if err != nil {
		return clusterctlProvider{}, err
	}
	version, err := developmentVersion(metadata)
	if err != nil {
		return clusterctlProvider{}, err
	}
	components, err := renderProvider(ctx, cfg)
	if err != nil {
		return clusterctlProvider{}, err
	}
	return clusterctlProvider{"lodia", clusterctlv1.ControlPlaneProviderType, version, components, metadata}, nil
}

func renderProvider(ctx context.Context, cfg *envconf.Config) ([]byte, error) {
	cluster, err := kindCluster(cfg.KubeconfigFile())
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(workDir(cfg), "release")
	if _, err := toolOutput(releaseComponentsCommand(ctx, cluster, dir)); err != nil {
		return nil, fmt.Errorf("make release-components into kind: %w", err)
	}
	return os.ReadFile(filepath.Join(dir, "control-plane-components.yaml"))
}

func requireTheKubeadmBootstrapGrant(ctx context.Context, cfg *envconf.Config) error {
	c, err := newClient(cfg)
	if err != nil {
		return err
	}
	deployment := &appsv1.Deployment{}
	key := client.ObjectKey{Namespace: kubeadmBootstrapNamespace, Name: "capi-kubeadm-bootstrap-controller-manager"}
	if err := c.Get(ctx, key, deployment); err != nil {
		return err
	}
	return requireOnlyGet(ctx, c, deployment)
}

func waitUntilTheProviderMayWrite(ctx context.Context, cfg *envconf.Config) error {
	c, err := newClient(cfg)
	if err != nil {
		return err
	}
	deployment := &appsv1.Deployment{}
	if err := c.Get(ctx, managerKey, deployment); err != nil {
		return err
	}
	provider, err := clusterctlproxy.NewClient(actingAs(cfg.Client().RESTConfig(), deployment), clientScheme, clientRequestTimeout, discoveryTimeout)
	if err != nil {
		return err
	}
	start := time.Now()
	if err := waitForTheOwnersKind(ctx, provider, 2*time.Second); err != nil {
		return fmt.Errorf("the API server takes no object that a LodiaControlPlane owns: %w", err)
	}
	fmt.Printf("the API server takes objects that a LodiaControlPlane owns after %s\n", time.Since(start).Round(time.Second))
	return nil
}

func lodiaVersion(ctx context.Context, lodia string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", lodia, "rev-parse", "--short=12", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("name the Lodia build: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func ko(ctx context.Context, cfg *envconf.Config, dir string, env []string, args ...string) ([]byte, error) {
	cluster, err := kindCluster(cfg.KubeconfigFile())
	if err != nil {
		return nil, err
	}
	run := append([]string{"run", koModule, "build", "--base-import-paths", "--platform=linux/" + goruntime.GOARCH}, args...)
	cmd := exec.CommandContext(ctx, "go", run...)
	cmd.Dir = dir
	cmd.Env = koEnv(os.Environ(), cluster, env...)
	out, err := toolOutput(cmd)
	if err != nil {
		return nil, fmt.Errorf("ko build into kind: %w", err)
	}
	return out, nil
}
