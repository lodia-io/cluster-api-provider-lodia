// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.lodia.io/lodia/api/crds"
	"go.lodia.io/lodia/api/policies"
	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	clusterctlv1 "sigs.k8s.io/cluster-api/cmd/clusterctl/api/v1alpha3"
	"sigs.k8s.io/cluster-api/util/secret"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/yaml"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
	"go.lodia.io/cluster-api-provider-lodia/internal/controller"
)

var (
	k8s          client.Client
	admin        *rest.Config
	asController *rest.Config
)

func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		fmt.Println("skipping the LodiaControlPlane controller tests: KUBEBUILDER_ASSETS is not set; run make test")
		os.Exit(0)
	}
	lodiaCRDs, err := lodiaCRDs()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Lodia's CRDs:", err)
		os.Exit(1)
	}
	capi, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "sigs.k8s.io/cluster-api").Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "find Cluster API's CRDs:", err)
		os.Exit(1)
	}
	env := &envtest.Environment{
		CRDDirectoryPaths: []string{
			filepath.Join("..", "..", "api", "crds"),
			filepath.Join(strings.TrimSpace(string(capi)), "core", "config", "crd", "bases"),
		},
		CRDs:                  lodiaCRDs,
		ErrorIfCRDPathMissing: true,
		UseExistingCluster:    new(false),
	}
	env.ControlPlane.GetAPIServer().Configure().Append("enable-admission-plugins", "OwnerReferencesPermissionEnforcement")
	cfg, err := env.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, "start envtest:", err)
		os.Exit(1)
	}
	stop := func(what string, err error) {
		fmt.Fprintln(os.Stderr, what+":", err)
		_ = env.Stop()
		os.Exit(1)
	}
	admin = cfg
	if k8s, err = client.New(cfg, client.Options{Scheme: controller.Scheme()}); err != nil {
		stop("client", err)
	}
	if err := installThePolicies(); err != nil {
		stop("the admission policies", err)
	}
	ctrl.SetLogger(zap.New(zap.UseDevMode(true)))
	if asController, err = boundToTheClusterRole(cfg); err != nil {
		stop("the controller's ClusterRole", err)
	}
	code := m.Run()
	if err := env.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, "stop envtest:", err)
	}
	os.Exit(code)
}

func lodiaCRDs() ([]*apiextensionsv1.CustomResourceDefinition, error) {
	files, err := fs.Glob(crds.FS, "*.yaml")
	if err != nil {
		return nil, err
	}
	var out []*apiextensionsv1.CustomResourceDefinition
	for _, f := range files {
		raw, err := crds.FS.ReadFile(f)
		if err != nil {
			return nil, err
		}
		crd := &apiextensionsv1.CustomResourceDefinition{}
		if err := yaml.UnmarshalStrict(raw, crd); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		out = append(out, crd)
	}
	return out, nil
}

func installThePolicies() error {
	ctx := context.Background()
	lodias, err := fs.Glob(policies.FS, "*.yaml")
	if err != nil {
		return err
	}
	for _, f := range lodias {
		if err := createEachObjectOf(ctx, policies.FS, f); err != nil {
			return err
		}
	}
	if err := createEachObjectOf(ctx, os.DirFS(filepath.Join("..", "..", "config", "policies")), "lodiacontrolplanes_crd.yaml"); err != nil {
		return err
	}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "policy-"}}
	if err := k8s.Create(ctx, ns); err != nil {
		return err
	}
	probe := &lodiav1alpha1.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns.Name, Name: "probe"},
		Spec: lodiav1alpha1.ControlPlaneSpec{
			Version:            "v1.35.0",
			DatastoreClassName: "probe",
			Endpoint:           lodiav1alpha1.Endpoint{NodePort: &lodiav1alpha1.NodePortEndpoint{}},
			Networking:         lodiav1alpha1.Networking{ServiceCIDRs: []lodiav1alpha1.CIDR{"10.96.0.0/12"}, PodCIDRs: []lodiav1alpha1.CIDR{"10.244.0.0/16"}},
		},
	}
	if err := k8s.Create(ctx, probe); err != nil {
		return err
	}
	return wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		return apierrors.IsForbidden(k8s.Delete(ctx, probe, client.DryRunAll)) && apierrors.IsForbidden(k8s.Delete(ctx, crdNamed(ownCRD), client.DryRunAll)), nil
	})
}

func createEachObjectOf(ctx context.Context, fsys fs.FS, name string) error {
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		return err
	}
	docs := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(raw)))
	for {
		doc, err := docs.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		obj := &unstructured.Unstructured{}
		if err := yaml.Unmarshal(doc, &obj.Object); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := k8s.Create(ctx, obj); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
}

func confirmedDelete(ctx context.Context, cp *lodiav1alpha1.ControlPlane) error {
	confirmation := fmt.Sprintf(`{"metadata":{"annotations":{%q:"true"}}}`, lodiav1alpha1.DeletionConfirmedAnnotation)
	if err := k8s.Patch(ctx, cp, client.RawPatch(types.MergePatchType, []byte(confirmation))); err != nil {
		return err
	}
	return k8s.Delete(ctx, cp)
}

func boundToTheClusterRole(cfg *rest.Config) (*rest.Config, error) {
	const user = "cluster-api-provider-lodia"
	ctx := context.Background()
	manifest, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "role.yaml"))
	if err != nil {
		return nil, err
	}
	role := &rbacv1.ClusterRole{}
	if err := yaml.UnmarshalStrict(manifest, role); err != nil {
		return nil, err
	}
	binding := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: user},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role.Name},
		Subjects:   []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: user}},
	}
	for _, obj := range []client.Object{role, binding} {
		if err := k8s.Create(ctx, obj); err != nil {
			return nil, err
		}
	}
	err = wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		review := &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{
			User:               user,
			ResourceAttributes: &authorizationv1.ResourceAttributes{Group: lodiav1alpha1.GroupVersion.Group, Resource: "controlplanes", Verb: "watch"},
		}}
		if err := k8s.Create(ctx, review); err != nil {
			return false, err
		}
		return review.Status.Allowed, nil
	})
	if err != nil {
		return nil, err
	}
	controller := rest.CopyConfig(cfg)
	controller.Impersonate = rest.ImpersonationConfig{UserName: user}
	return controller, nil
}

func startManager(t *testing.T, ns string) ctrl.Manager {
	t.Helper()
	return startManagerWith(t, controller.Config{Namespace: ns, Concurrency: 10})
}

func startManagerWith(t *testing.T, c controller.Config, with ...func(*ctrl.Options)) ctrl.Manager {
	t.Helper()
	return startManagerOn(t, asController, c, with...)
}

func startManagerOn(t *testing.T, cfg *rest.Config, c controller.Config, with ...func(*ctrl.Options)) ctrl.Manager {
	t.Helper()
	forTheTest := func(options *ctrl.Options) {
		options.Metrics = metricsserver.Options{BindAddress: "0"}
		options.Controller = config.Controller{SkipNameValidation: new(true)}
	}
	mgr, err := controller.NewManager(cfg, c, append([]func(*ctrl.Options){forTheTest}, with...)...)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("manager: %v", err)
		}
	})
	return mgr
}

func direct(t *testing.T, funcs interceptor.Funcs) *controller.Reconciler {
	t.Helper()
	c, err := client.NewWithWatch(asController, client.Options{Scheme: controller.Scheme()})
	if err != nil {
		t.Fatal(err)
	}
	intercepted := interceptor.NewClient(c, funcs)
	return &controller.Reconciler{Client: intercepted, APIReader: intercepted}
}

func pass(ctx context.Context, r *controller.Reconciler, lcp *v1alpha1.LodiaControlPlane) error {
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(lcp)})
	return err
}

func passes(t *testing.T, r *controller.Reconciler, lcp *v1alpha1.LodiaControlPlane) {
	t.Helper()
	if err := pass(t.Context(), r, lcp); err != nil {
		t.Fatal(err)
	}
}

func fails(t *testing.T, r *controller.Reconciler, lcp *v1alpha1.LodiaControlPlane, message string) {
	t.Helper()
	if err := pass(t.Context(), r, lcp); err == nil || !strings.Contains(err.Error(), message) {
		t.Fatalf("the pass returned %v, want %q in it", err, message)
	}
}

func untilBlockMove(t *testing.T, r *controller.Reconciler, lcp *v1alpha1.LodiaControlPlane) {
	t.Helper()
	for range 5 {
		if err := pass(t.Context(), r, lcp); err != nil {
			t.Fatal(err)
		}
		get(t, lcp)
		if _, ok := lcp.Annotations[clusterctlv1.BlockMoveAnnotation]; ok {
			return
		}
	}
	t.Fatal("no block-move annotation after five passes")
}

func namespace(t *testing.T) string {
	t.Helper()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "test-"}}
	if err := k8s.Create(t.Context(), ns); err != nil {
		t.Fatal(err)
	}
	return ns.Name
}

func spec() v1alpha1.LodiaControlPlaneSpec {
	return v1alpha1.LodiaControlPlaneSpec{
		Version: "v1.35.8",
		LodiaControlPlaneTemplateResourceSpec: v1alpha1.LodiaControlPlaneTemplateResourceSpec{
			DatastoreClassName: "fast",
			Endpoint:           lodiav1alpha1.Endpoint{NodePort: &lodiav1alpha1.NodePortEndpoint{}},
			APIServer:          &lodiav1alpha1.APIServer{CertSANs: []lodiav1alpha1.Hostname{"api.alpha.example.com"}},
			Placement:          &lodiav1alpha1.Placement{PriorityClassName: "tenant-control-planes"},
			Maintenance:        &lodiav1alpha1.Maintenance{TimeWindow: lodiav1alpha1.MaintenanceWindow{Begin: "01:00", End: "03:00"}},
			Health:             &lodiav1alpha1.Health{HoldControllerManager: new(false)},
		},
	}
}

var everyOptionalField = map[string]func(*v1alpha1.LodiaControlPlaneTemplateResourceSpec){
	"with high availability": func(s *v1alpha1.LodiaControlPlaneTemplateResourceSpec) {
		optionalFields(s)
		s.HighAvailability = lodiav1alpha1.HighAvailability{FailureTolerance: "Node"}
		s.Endpoint = lodiav1alpha1.Endpoint{LoadBalancer: &lodiav1alpha1.LoadBalancerEndpoint{ExternalTrafficPolicy: corev1.ServiceExternalTrafficPolicyLocal}}
		s.APIServer.Replicas = 2
	},
	"without high availability": optionalFields,
	"with forwarded zones": func(s *v1alpha1.LodiaControlPlaneTemplateResourceSpec) {
		optionalFields(s)
		s.Addons.CoreDNS = &lodiav1alpha1.CoreDNS{Enabled: new(true), Replicas: 3, ForwardZones: []lodiav1alpha1.ForwardZone{
			{Zone: "corp.example", Upstreams: []lodiav1alpha1.DNSUpstream{"10.0.0.53", "[fd00::53]:5353"}},
		}}
	},
	"with a load balancer without settings": func(s *v1alpha1.LodiaControlPlaneTemplateResourceSpec) {
		optionalFields(s)
		s.Endpoint = lodiav1alpha1.Endpoint{LoadBalancer: &lodiav1alpha1.LoadBalancerEndpoint{}}
	},
	"with public discovery": func(s *v1alpha1.LodiaControlPlaneTemplateResourceSpec) {
		optionalFields(s)
		s.ServiceAccount = &lodiav1alpha1.ServiceAccount{Discovery: lodiav1alpha1.ServiceAccountDiscoveryPublic}
	},
}

func optionalFields(s *v1alpha1.LodiaControlPlaneTemplateResourceSpec) {
	s.APIServer.ExtraArgs = []lodiav1alpha1.Arg{{Name: "max-requests-inflight", Value: new(lodiav1alpha1.FlagValue("800"))}, {Name: "default-watch-cache-size", Value: new(lodiav1alpha1.FlagValue("200"))}}
	s.APIServer.Audit = lodiav1alpha1.Audit{Policy: lodiav1alpha1.AuditPolicy{Rules: []lodiav1alpha1.AuditPolicyRule{
		{Level: "Metadata", Namespaces: []string{"", "kube-system"}},
		{Level: "None", Verbs: []string{"get", "list"}, OmitManagedFields: new(false)},
	}}}
	s.APIServer.Admission = lodiav1alpha1.Admission{
		EventRateLimit: lodiav1alpha1.EventRateLimit{Limits: []lodiav1alpha1.EventLimit{{Type: "Namespace", QPS: 500, Burst: 1000}}},
		PodSecurity: lodiav1alpha1.PodSecurity{
			Defaults: &lodiav1alpha1.PodSecurityDefaults{
				Enforce: "baseline", EnforceVersion: "v1.38",
				Audit: "restricted", AuditVersion: "latest",
				Warn: "restricted", WarnVersion: "latest",
			},
			Exemptions: lodiav1alpha1.PodSecurityExemptions{Namespaces: []string{"kube-flannel"}},
		},
	}
	s.ControllerManager = &lodiav1alpha1.Component{ExtraArgs: []lodiav1alpha1.Arg{{Name: "concurrent-deployment-syncs", Value: new(lodiav1alpha1.FlagValue("3"))}}}
	s.Scheduler = &lodiav1alpha1.Scheduler{
		ExtraArgs: []lodiav1alpha1.Arg{{Name: "leader-elect-lease-duration", Value: new(lodiav1alpha1.FlagValue("30s"))}},
		NodeResourcesFit: lodiav1alpha1.NodeResourcesFit{ScoringStrategy: lodiav1alpha1.ScoringStrategy{
			Type:      "MostAllocated",
			Resources: []lodiav1alpha1.ScoringResource{{Name: "nvidia.com/gpu", Weight: 100}, {Name: "cpu", Weight: 1}},
		}},
	}
	s.Addons = &lodiav1alpha1.Addons{CoreDNS: &lodiav1alpha1.CoreDNS{Enabled: new(false), Replicas: 3}}
	s.ServiceAccount = &lodiav1alpha1.ServiceAccount{Issuer: "https://issuer.example.com"}
}

func create(t *testing.T, ns, name string, mutate ...func(*clusterv1.Cluster, *v1alpha1.LodiaControlPlane)) (*clusterv1.Cluster, *v1alpha1.LodiaControlPlane) {
	t.Helper()
	cluster := &clusterv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: clusterv1.ClusterSpec{
			ClusterNetwork: clusterv1.ClusterNetwork{
				Services:      clusterv1.NetworkRanges{CIDRBlocks: []string{"10.128.0.0/12"}},
				Pods:          clusterv1.NetworkRanges{CIDRBlocks: []string{"192.168.0.0/16"}},
				ServiceDomain: "tenant.local",
			},
			ControlPlaneRef: clusterv1.ContractVersionedObjectReference{
				APIGroup: v1alpha1.GroupVersion.Group, Kind: "LodiaControlPlane", Name: name + "-cp",
			},
		},
	}
	lcp := &v1alpha1.LodiaControlPlane{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: ns,
			Name:      name + "-cp",
			Labels:    map[string]string{clusterv1.ClusterNameLabel: name},
		},
		Spec: spec(),
	}
	for _, m := range mutate {
		m(cluster, lcp)
	}
	if err := k8s.Create(t.Context(), cluster); err != nil {
		t.Fatal(err)
	}
	lcp.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: clusterv1.GroupVersion.String(), Kind: "Cluster", Name: cluster.Name, UID: cluster.UID,
	}}
	if err := k8s.Create(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	return cluster, lcp
}

type ca struct{ cert, key []byte }

func newCA(t *testing.T) ca {
	t.Helper()
	certificate := &secret.Certificate{Purpose: secret.ClusterCA}
	if err := certificate.Generate(); err != nil {
		t.Fatal(err)
	}
	return ca{cert: certificate.KeyPair.Cert, key: certificate.KeyPair.Key}
}

func ownedBy(cp *lodiav1alpha1.ControlPlane) []metav1.OwnerReference {
	return []metav1.OwnerReference{*metav1.NewControllerRef(cp, lodiav1alpha1.GroupVersion.WithKind("ControlPlane"))}
}

func lodiaSecrets(t *testing.T, cluster *clusterv1.Cluster, owners []metav1.OwnerReference) ca {
	t.Helper()
	issued := newCA(t)
	kubeconfig := func(api clientcmdapi.Cluster, user clientcmdapi.AuthInfo) []byte {
		api.Server = lodiav1alpha1.APIServerServiceURL(cluster.Namespace, cluster.Name)
		raw, err := clientcmd.Write(clientcmdapi.Config{
			Clusters:       map[string]*clientcmdapi.Cluster{cluster.Name: &api},
			AuthInfos:      map[string]*clientcmdapi.AuthInfo{"lodia-cluster-api": &user},
			Contexts:       map[string]*clientcmdapi.Context{cluster.Name: {Cluster: cluster.Name, AuthInfo: "lodia-cluster-api"}},
			CurrentContext: cluster.Name,
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for name, data := range map[string]map[string][]byte{
		credentialSecretOf(cluster).Name: {
			lodiav1alpha1.KubeconfigKey: kubeconfig(clientcmdapi.Cluster{CertificateAuthority: lodiav1alpha1.CACertKey}, clientcmdapi.AuthInfo{TokenFile: lodiav1alpha1.TokenKey}),
			lodiav1alpha1.ValueKey:      kubeconfig(clientcmdapi.Cluster{CertificateAuthorityData: issued.cert}, clientcmdapi.AuthInfo{Token: "a-token"}),
			lodiav1alpha1.TokenKey:      []byte("a-token"),
			lodiav1alpha1.CACertKey:     issued.cert,
		},
		cluster.Name + "-cakey-cluster": {lodiav1alpha1.TLSCertKey: issued.cert, lodiav1alpha1.TLSPrivateKeyKey: issued.key},
	} {
		s := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:       cluster.Namespace,
				Name:            name,
				OwnerReferences: owners,
			},
			Data: data,
		}
		if err := k8s.Create(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	return issued
}

func setReady(t *testing.T, cp *lodiav1alpha1.ControlPlane) {
	t.Helper()
	now := metav1.Now()
	cp.Status = lodiav1alpha1.ControlPlaneStatus{
		ObservedGeneration: new(cp.Generation),
		Endpoint: lodiav1alpha1.EndpointStatus{
			APIServer:    lodiav1alpha1.HostPort{Host: "203.0.113.10", Port: 31443},
			Konnectivity: lodiav1alpha1.HostPort{Host: "203.0.113.10", Port: 31132},
			InCluster:    lodiav1alpha1.HostPort{Host: "203.0.113.10", Port: 31443},
		},
		Kubernetes: &lodiav1alpha1.KubernetesStatus{Version: "v1.35.8"},
		Conditions: []metav1.Condition{
			{
				Type: lodiav1alpha1.ConditionReachable, Status: metav1.ConditionTrue, Reason: lodiav1alpha1.ReasonReachable,
				Message: "the public endpoint answers /readyz", ObservedGeneration: cp.Generation, LastTransitionTime: now,
			},
			{
				Type: lodiav1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: lodiav1alpha1.ReasonReady,
				Message: "every readiness condition is True", ObservedGeneration: cp.Generation, LastTransitionTime: now,
			},
			{
				Type: lodiav1alpha1.ConditionProgressing, Status: metav1.ConditionFalse, Reason: lodiav1alpha1.ReasonIdle,
				Message: "no upgrade is running", ObservedGeneration: cp.Generation, LastTransitionTime: now,
			},
		},
	}
	if err := k8s.Status().Update(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, obj client.Object) {
	t.Helper()
	if err := k8s.Get(t.Context(), client.ObjectKeyFromObject(obj), obj); err != nil {
		t.Fatal(err)
	}
}

func controlPlaneOf(cluster *clusterv1.Cluster) *lodiav1alpha1.ControlPlane {
	return &lodiav1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: cluster.Name}}
}

func secretOf(cluster *clusterv1.Cluster, purpose secret.Purpose) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: secret.Name(cluster.Name, purpose)}}
}

func credentialOf(cluster *clusterv1.Cluster) *lodiav1alpha1.ComponentCredential {
	return &lodiav1alpha1.ComponentCredential{ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: cluster.Name + ".cluster-api"}}
}

func credentialSecretOf(cluster *clusterv1.Cluster) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: cluster.Name + ".cluster-api.kubeconfig"}}
}

func absent(t *testing.T, objs ...client.Object) {
	t.Helper()
	for _, obj := range objs {
		if err := k8s.Get(t.Context(), client.ObjectKeyFromObject(obj), obj); !apierrors.IsNotFound(err) {
			t.Errorf("%T %s: want it absent, got %v", obj, obj.GetName(), err)
		}
	}
}

func ready(lcp *v1alpha1.LodiaControlPlane, status metav1.ConditionStatus, reason, message string) error {
	c := meta.FindStatusCondition(lcp.Status.Conditions, clusterv1.ReadyCondition)
	if c == nil || c.Status != status || c.Reason != reason || !strings.Contains(c.Message, message) {
		return fmt.Errorf("Ready is %+v, want %s %s with %q", c, status, reason, message)
	}
	return nil
}

func eventually(t *testing.T, check func() error) {
	t.Helper()
	var last error
	err := wait.PollUntilContextTimeout(t.Context(), 100*time.Millisecond, 30*time.Second, true, func(context.Context) (bool, error) {
		last = check()
		return last == nil, nil
	})
	if err != nil {
		t.Fatalf("%v: %v", err, last)
	}
}

func consistently(t *testing.T, check func() error) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if err := check(); err != nil {
			t.Fatal(err)
		}
	}
}

func isSecretApply(obj runtime.ApplyConfiguration, name string) bool {
	named, ok := obj.(interface{ GetName() string })
	return ok && isApplyOf(obj, "Secret") && named.GetName() == name
}

func isApplyOf(obj runtime.ApplyConfiguration, kind string) bool {
	u, ok := obj.(interface{ GetKind() string })
	return ok && u.GetKind() == kind
}

func isControlPlaneApply(obj runtime.ApplyConfiguration) bool { return isApplyOf(obj, "ControlPlane") }

func isCredentialApply(obj runtime.ApplyConfiguration) bool {
	return isApplyOf(obj, "ComponentCredential")
}

func condition(lcp *v1alpha1.LodiaControlPlane, conditionType string) *metav1.Condition {
	return meta.FindStatusCondition(lcp.Status.Conditions, conditionType)
}

func available(t *testing.T, lcp *v1alpha1.LodiaControlPlane, status metav1.ConditionStatus, reason string) {
	t.Helper()
	if c := condition(lcp, clusterv1.AvailableCondition); c == nil || c.Status != status || c.Reason != reason {
		t.Errorf("Available is %+v, want %s %s", c, status, reason)
	}
}

func rollingOut(t *testing.T, lcp *v1alpha1.LodiaControlPlane, status metav1.ConditionStatus, reason string) {
	t.Helper()
	if c := condition(lcp, clusterv1.RollingOutCondition); c == nil || c.Status != status || c.Reason != reason {
		t.Errorf("RollingOut is %+v, want %s %s", c, status, reason)
	}
}

func initialized(t *testing.T, lcp *v1alpha1.LodiaControlPlane) {
	t.Helper()
	if i := lcp.Status.Initialization.ControlPlaneInitialized; i == nil || !*i {
		t.Errorf("not initialized: %+v", lcp.Status.Initialization)
	}
}

func updateSpec(t *testing.T, lcp *v1alpha1.LodiaControlPlane, change func(*v1alpha1.LodiaControlPlane)) {
	t.Helper()
	before := lcp.DeepCopy()
	change(lcp)
	if err := k8s.Patch(t.Context(), lcp, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
}

func createdControlPlane(t *testing.T, name string) (*clusterv1.Cluster, *v1alpha1.LodiaControlPlane, *lodiav1alpha1.ControlPlane, *controller.Reconciler) {
	t.Helper()
	cluster, lcp := create(t, namespace(t), name)
	r := direct(t, interceptor.Funcs{})
	untilBlockMove(t, r, lcp)
	passes(t, r, lcp)
	cp := controlPlaneOf(cluster)
	get(t, cp)
	return cluster, lcp, cp, r
}

func readyControlPlane(t *testing.T, name string) (*clusterv1.Cluster, *v1alpha1.LodiaControlPlane, *lodiav1alpha1.ControlPlane, *controller.Reconciler, ca) {
	t.Helper()
	cluster, lcp, cp, r := createdControlPlane(t, name)
	setReady(t, cp)
	issued := lodiaSecrets(t, cluster, ownedBy(cp))
	passes(t, r, lcp)
	get(t, lcp)
	initialized(t, lcp)
	return cluster, lcp, cp, r, issued
}
