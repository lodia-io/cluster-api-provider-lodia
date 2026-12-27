// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

// Package controller keeps one Lodia ControlPlane for each LodiaControlPlane, and reports it to Cluster API.
package controller

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	clusterctlv1 "sigs.k8s.io/cluster-api/cmd/clusterctl/api/v1alpha3"
	"sigs.k8s.io/cluster-api/util"
	"sigs.k8s.io/cluster-api/util/annotations"
	"sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/cluster-api/util/finalizers"
	"sigs.k8s.io/cluster-api/util/flags"
	capilabels "sigs.k8s.io/cluster-api/util/labels"
	"sigs.k8s.io/cluster-api/util/patch"
	"sigs.k8s.io/cluster-api/util/paused"
	"sigs.k8s.io/cluster-api/util/predicates"
	"sigs.k8s.io/cluster-api/util/secret"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

const (
	Name             = "lodiacontrolplane"
	FieldManager     = "cluster-api-provider-lodia"
	LeaderElectionID = "controlplane.lodia.io"

	component = "cluster-api"
)

// +kubebuilder:rbac:groups=controlplane.lodia.io,resources=lodiacontrolplanes,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=controlplane.lodia.io,resources=lodiacontrolplanes/status,verbs=patch
// +kubebuilder:rbac:groups=controlplane.lodia.io,resources=lodiacontrolplanes/finalizers,verbs=update
// +kubebuilder:rbac:groups=lodia.io,resources=controlplanes,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups=lodia.io,resources=componentcredentials,verbs=get;list;watch;create;patch
// +kubebuilder:rbac:groups=cluster.x-k8s.io,resources=clusters,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;patch
// +kubebuilder:rbac:groups=authentication.k8s.io,resources=tokenreviews,verbs=create
// +kubebuilder:rbac:groups=authorization.k8s.io,resources=subjectaccessreviews,verbs=create

var (
	controlPlaneKind = lodiav1alpha1.GroupVersion.WithKind("ControlPlane")
	credentialKind   = lodiav1alpha1.GroupVersion.WithKind("ComponentCredential")
	secretKind       = corev1.SchemeGroupVersion.WithKind("Secret")
)

var ownedConditions = patch.WithOwnedConditions{Conditions: []string{clusterv1.ReadyCondition, clusterv1.AvailableCondition, clusterv1.RollingOutCondition, clusterv1.DeletingCondition}}

// The Cluster's ControlPlaneAvailable mirrors Available, and must not change with each step of a deletion: only Deleting says the step.
const deletingMessage = "the LodiaControlPlane is being deleted: its condition Deleting says what it waits for"

type Reconciler struct {
	client.Client

	// APIReader reads past the cache, which lags behind, and keeps of Secrets only their metadata.
	APIReader client.Reader

	// lastApplies holds a map[string]lastApply for each LodiaControlPlane, by the names of its objects.
	lastApplies sync.Map
}

func Scheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(clusterv1.AddToScheme(scheme))
	utilruntime.Must(lodiav1alpha1.AddToScheme(scheme))
	utilruntime.Must(v1alpha1.AddToScheme(scheme))
	return scheme
}

type Config struct {
	Namespace        string
	WatchFilterValue string
	SyncPeriod       time.Duration
	Concurrency      int
	LeaderElect      bool
	LeaseDuration    time.Duration
	RenewDeadline    time.Duration
	RetryPeriod      time.Duration
	HealthAddr       string
	ProfilerAddress  string
	Diagnostics      flags.ManagerOptions
}

func ManagerOptions(c Config) (ctrl.Options, error) {
	cacheOptions := cache.Options{DefaultTransform: trimmed, SyncPeriod: &c.SyncPeriod, ReaderFailOnMissingInformer: true}
	if c.Namespace != "" {
		cacheOptions.DefaultNamespaces = map[string]cache.Config{c.Namespace: {}}
	}
	_, metrics, err := flags.GetManagerOptions(c.Diagnostics)
	if err != nil {
		return ctrl.Options{}, err
	}
	return ctrl.Options{
		Scheme:                 Scheme(),
		Metrics:                *metrics,
		HealthProbeBindAddress: c.HealthAddr,
		PprofBindAddress:       c.ProfilerAddress,
		LeaderElection:         c.LeaderElect,
		LeaderElectionID:       LeaderElectionID,
		LeaseDuration:          &c.LeaseDuration,
		RenewDeadline:          &c.RenewDeadline,
		RetryPeriod:            &c.RetryPeriod,
		Cache:                  cacheOptions,
		Client:                 client.Options{Cache: &client.CacheOptions{Unstructured: true}},
	}, nil
}

// The cache keeps what a pass reads: of managedFields the provider's own entry, and no labels and annotations where it has only the metadata.
// kubectl keeps the data of a Secret that it applied in an annotation:
// https://github.com/kubernetes/api/blob/v0.37.3/core/v1/annotation_key_constants.go
func trimmed(o any) (any, error) {
	if m, ok := o.(*metav1.PartialObjectMetadata); ok {
		m.Labels, m.Annotations = nil, nil
	}
	obj := o.(client.Object)
	var own []metav1.ManagedFieldsEntry
	if record := recordOf(obj); record.Manager != "" {
		own = append(own, record)
	}
	obj.SetManagedFields(own)
	return o, nil
}

// NewManager builds the manager for the binary and for the tests, so that both run the same one.
func NewManager(restConfig *rest.Config, c Config, with ...func(*ctrl.Options)) (ctrl.Manager, error) {
	options, err := ManagerOptions(c)
	if err != nil {
		return nil, fmt.Errorf("build the manager options: %w", err)
	}
	for _, change := range with {
		change(&options)
	}
	mgr, err := ctrl.NewManager(restConfig, options)
	if err != nil {
		return nil, fmt.Errorf("create the manager: %w", err)
	}
	if err := (&Reconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader()}).SetupWithManager(mgr, c); err != nil {
		return nil, fmt.Errorf("set up the controller: %w", err)
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return nil, fmt.Errorf("add the health check: %w", err)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return nil, fmt.Errorf("add the readiness check: %w", err)
	}
	return mgr, nil
}

// One tenant's blocked write must not hold up the others: hence several workers, and a bound on each pass.
func ControllerOptions(c Config) controller.Options {
	return controller.Options{MaxConcurrentReconciles: c.Concurrency, ReconciliationTimeout: time.Minute}
}

func (r *Reconciler) SetupWithManager(mgr ctrl.Manager, c Config) error {
	watched := predicates.ResourceHasFilterLabel(mgr.GetScheme(), mgr.GetLogger().WithValues("controller", Name), c.WatchFilterValue)
	forCluster := func(ctx context.Context, namespace, name string) []reconcile.Request {
		cluster := &clusterv1.Cluster{}
		if err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, cluster); err != nil {
			return nil
		}
		// None of the objects named after a Cluster carries the watch-filter label, so the Cluster's counts.
		if c.WatchFilterValue != "" && !capilabels.HasWatchLabel(cluster, c.WatchFilterValue) {
			return nil
		}
		return lodiaControlPlaneOf(cluster)
	}
	namedAfterACluster := func(suffixes ...string) handler.EventHandler {
		return handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
			for _, suffix := range suffixes {
				if name, ok := strings.CutSuffix(o.GetName(), suffix); ok {
					return forCluster(ctx, o.GetNamespace(), name)
				}
			}
			return nil
		})
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named(Name).
		WithOptions(ControllerOptions(c)).
		For(&v1alpha1.LodiaControlPlane{}, builder.WithPredicates(watched)).
		Watches(&clusterv1.Cluster{},
			handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
				return lodiaControlPlaneOf(o.(*clusterv1.Cluster))
			}),
			builder.WithPredicates(watched)).
		Watches(controlPlane("", ""), namedAfterACluster("")).
		WatchesMetadata(&lodiav1alpha1.ComponentCredential{}, namedAfterACluster(credentialName(""))).
		WatchesMetadata(&corev1.Secret{}, namedAfterACluster(
			lodiav1alpha1.ComponentCredentialSecretName(credentialName("")), secret.Name("", secret.Kubeconfig), secret.Name("", secret.ClusterCA))).
		Complete(r)
}

func lodiaControlPlaneOf(cluster *clusterv1.Cluster) []reconcile.Request {
	ref := cluster.Spec.ControlPlaneRef
	if ref.APIGroup != v1alpha1.GroupVersion.Group || ref.Kind != "LodiaControlPlane" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKey{Namespace: cluster.Namespace, Name: ref.Name}}}
}

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (_ ctrl.Result, reterr error) {
	lcp := &v1alpha1.LodiaControlPlane{}
	if err := r.Get(ctx, req.NamespacedName, lcp); apierrors.IsNotFound(err) {
		r.lastApplies.Delete(req.NamespacedName)
		return ctrl.Result{}, nil
	} else if err != nil {
		return ctrl.Result{}, err
	}
	// A copy that clusterctl's move or a restore made is refused before the pass does anything else, block-move included.
	// A deleting copy is not, so that its finalizer can go.
	if uid, ok := lcp.Annotations[v1alpha1.UIDAnnotation]; ok && uid != string(lcp.UID) && lcp.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.refuseCopy(ctx, lcp, uid)
	}
	cluster, err := util.GetOwnerCluster(ctx, r.Client, lcp.ObjectMeta)
	clusterIsGone := apierrors.IsNotFound(err)
	if !lcp.DeletionTimestamp.IsZero() && cluster == nil && (err == nil || clusterIsGone) {
		return ctrl.Result{}, r.reconcileDeleteWithoutCluster(ctx, lcp, clusterIsGone)
	}
	// Without an owner reference, the one that Cluster API writes starts the next pass.
	if err != nil || cluster == nil {
		return ctrl.Result{}, err
	}
	if added, err := finalizers.EnsureFinalizer(ctx, r.Client, lcp, v1alpha1.Finalizer); err != nil || added {
		return ctrl.Result{}, err
	}
	patchHelper, err := patch.NewHelper(lcp, r.Client)
	if err != nil {
		return ctrl.Result{}, err
	}
	if isPaused, requeue, err := paused.EnsurePausedCondition(ctx, r.Client, cluster, lcp); err != nil || isPaused || requeue {
		return ctrl.Result{}, err
	}
	if !lcp.DeletionTimestamp.IsZero() {
		// EnsurePausedCondition may have set a new observedGeneration in memory alone.
		// The first helper would write that on the pass that releases the finalizer.
		if patchHelper, err = patch.NewHelper(lcp, r.Client); err != nil {
			return ctrl.Result{}, err
		}
	}
	defer func() {
		reterr = errors.Join(reterr, patchHelper.Patch(ctx, lcp, ownedConditions))
	}()

	if !lcp.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.reconcileDelete(ctx, cluster, lcp)
	}
	return ctrl.Result{}, r.reconcileNormal(ctx, cluster, lcp)
}

func (r *Reconciler) reconcileNormal(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane) error {
	_, hasUID := lcp.Annotations[v1alpha1.UIDAnnotation]
	if _, hasBlockMove := lcp.Annotations[clusterctlv1.BlockMoveAnnotation]; !hasBlockMove || !hasUID {
		written := map[string]string{}
		if !hasBlockMove {
			written[clusterctlv1.BlockMoveAnnotation] = "true"
		}
		if !hasUID {
			written[v1alpha1.UIDAnnotation] = string(lcp.UID)
		}
		return r.annotate(ctx, lcp, written)
	}
	lcp.Status.ExternalManagedControlPlane = new(true)
	setNotDeleting(lcp)

	spec, err := controlPlaneSpec(cluster, lcp)
	if err != nil {
		return err
	}
	cp := controlPlane(cluster.Namespace, cluster.Name)
	settled, err := r.current(ctx, lcp, cp, spec)
	if err != nil {
		return reportWriteError(lcp, err)
	}
	if cp.GetUID() == "" {
		initialized, err := r.initialized(ctx, lcp)
		if err != nil {
			return err
		}
		if initialized {
			reportLost(lcp, cluster.Name)
			return nil
		}
	}

	var applyErr error
	if !settled {
		var applied *unstructured.Unstructured
		if applied, applyErr = r.apply(ctx, cluster, lcp, cp, spec, map[string]any{"spec": spec}); applyErr == nil {
			if cp.GetUID() == "" {
				ctrl.LoggerFrom(ctx).Info("created the ControlPlane", "controlPlane", klog.KObj(applied))
			}
			cp = applied
		}
	}
	if cp.GetUID() == "" {
		return reportWriteError(lcp, applyErr)
	}
	credentialErr := r.applyCredential(ctx, cluster, lcp)
	copied, copyErrs := r.copySecrets(ctx, cluster, lcp, cp)
	accessErrs := append([]error{credentialErr}, copyErrs...)
	if err := report(cluster, lcp, cp, copied); err != nil {
		return errors.Join(err, applyErr, errors.Join(accessErrs...))
	}
	err = errors.Join(reportWriteError(lcp, accessErrs...), reportWriteError(lcp, applyErr))
	// The stored ControlPlane, whose Ready this is, may lack the edit that the failed apply carried.
	// The cause stays in the log: a text that differs at each try would be a status write, whose event starts the next try without a back-off.
	if applyErr != nil && conditions.IsTrue(lcp, clusterv1.ReadyCondition) {
		conditions.Set(lcp, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionUnknown,
			Reason:  lodiav1alpha1.ReasonLatestGenerationNotObserved,
			Message: fmt.Sprintf("the last apply of ControlPlane %s failed, so it may lack your last edit; the provider tries again", cp.GetName())})
	}
	return err
}

// The patch is locked on the resourceVersion that the pass read.
// From a cache that lags behind, an unlocked one could replace the UID that a copy carries with the copy's own, and the next pass would trust it.
// lcp stays as it was read, so that the deferred patch does not send the annotations again.
func (r *Reconciler) annotate(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, written map[string]string) error {
	annotated := lcp.DeepCopy()
	annotations.AddAnnotations(annotated, written)
	return r.Patch(ctx, annotated, client.MergeFromWithOptions(lcp, client.MergeFromWithOptimisticLock{}))
}

func controlPlane(namespace, name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(controlPlaneKind)
	u.SetNamespace(namespace)
	u.SetName(name)
	return u
}

func metadata(kind schema.GroupVersionKind, namespace, name string) *metav1.PartialObjectMetadata {
	m := &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	m.SetGroupVersionKind(kind)
	return m
}

// current fills obj with what is stored, leaves it without a UID if there is nothing, and says whether it is settled.
// The cache lags behind, so it is believed only where it shows a settled object.
func (r *Reconciler) current(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, obj client.Object, from any) (bool, error) {
	key := client.ObjectKeyFromObject(obj)
	if err := r.Get(ctx, key, obj); client.IgnoreNotFound(err) != nil {
		return false, err
	} else if err == nil && metav1.IsControlledBy(obj, lcp) && r.settled(lcp, obj, from) {
		return true, nil
	}
	if err := r.APIReader.Get(ctx, key, obj); err != nil {
		obj.SetUID("")
		return false, client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(obj, lcp) {
		return false, &controlledElsewhereError{object: obj}
	}
	return r.settled(lcp, obj, from), nil
}

// A lastApply is what an object was last applied from, and the API server's record of that apply.
type lastApply struct {
	from   any
	record metav1.ManagedFieldsEntry
}

// Two passes never run for one LodiaControlPlane at the same time, so its map needs no lock.
func (r *Reconciler) lastAppliesOf(lcp *v1alpha1.LodiaControlPlane) map[string]lastApply {
	applies, _ := r.lastApplies.LoadOrStore(client.ObjectKeyFromObject(lcp), map[string]lastApply{})
	return applies.(map[string]lastApply)
}

// settled says that a pass has nothing to write to obj: it is being deleted, or its last apply was from the same input and still stands.
func (r *Reconciler) settled(lcp *v1alpha1.LodiaControlPlane, obj client.Object, from any) bool {
	last, ok := r.lastAppliesOf(lcp)[obj.GetName()]
	return !obj.GetDeletionTimestamp().IsZero() ||
		ok && equality.Semantic.DeepEqual(last.record, recordOf(obj)) && reflect.DeepEqual(last.from, from)
}

// recordOf is the API server's record of the provider's applies to obj: the fields, and when the last one changed obj.
// The time is for an apply of the provider's own that lands late, with older values of the same fields.
// A field that somebody else changes or removes leaves the record:
// https://github.com/kubernetes-sigs/structured-merge-diff/blob/v6.4.2/merge/update.go#L131-L151
func recordOf(obj client.Object) metav1.ManagedFieldsEntry {
	for _, m := range obj.GetManagedFields() {
		if m.Manager == FieldManager && m.Operation == metav1.ManagedFieldsOperationApply {
			return m
		}
	}
	return metav1.ManagedFieldsEntry{}
}

// A stale LodiaControlPlane would make anew a ControlPlane that was already reported, so this reads past the cache.
func (r *Reconciler) initialized(ctx context.Context, lcp *v1alpha1.LodiaControlPlane) (bool, error) {
	fresh := &v1alpha1.LodiaControlPlane{}
	if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(lcp), fresh); err != nil {
		return false, err
	}
	initialized := fresh.Status.Initialization.ControlPlaneInitialized
	return initialized != nil && *initialized, nil
}

func controlPlaneSpec(cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane) (map[string]any, error) {
	spec, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&lcp.Spec)
	if err != nil {
		return nil, err
	}
	delete(spec, "controlPlaneEndpoint")
	dropEmpty(spec)
	network := cluster.Spec.ClusterNetwork
	spec["networking"], err = runtime.DefaultUnstructuredConverter.ToUnstructured(&lodiav1alpha1.Networking{
		ServiceCIDRs:  cidrs(network.Services.CIDRBlocks),
		PodCIDRs:      cidrs(network.Pods.CIDRBlocks),
		ClusterDomain: lodiav1alpha1.Hostname(network.ServiceDomain),
	})
	return spec, err
}

// An apply that empties an object leaves null in its place, which the schema refuses:
// https://github.com/kubernetes-sigs/structured-merge-diff/issues/305
// An empty object says what an absent one does, but for a mode of the endpoint.
func dropEmpty(fields map[string]any) {
	for name, value := range fields {
		object, ok := value.(map[string]any)
		if !ok {
			continue
		}
		dropEmpty(object)
		if len(object) == 0 && name != "loadBalancer" && name != "nodePort" {
			delete(fields, name)
		}
	}
}

// apply writes content to obj, as current left it, and returns what is stored.
func (r *Reconciler) apply(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, obj client.Object, from any, content map[string]any) (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{Object: content}
	u.SetGroupVersionKind(obj.GetObjectKind().GroupVersionKind())
	u.SetNamespace(cluster.Namespace)
	u.SetName(obj.GetName())
	// With the UID, an object gone since the read fails the apply instead of being created anew.
	u.SetUID(obj.GetUID())
	u.SetLabels(map[string]string{clusterv1.ClusterNameLabel: cluster.Name})
	u.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(lcp, v1alpha1.GroupVersion.WithKind("LodiaControlPlane"))})
	if err := r.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), client.FieldOwner(FieldManager), client.ForceOwnership); err != nil {
		return nil, &applyError{kind: u.GetKind(), name: u.GetName(), err: err}
	}
	r.lastAppliesOf(lcp)[obj.GetName()] = lastApply{from: from, record: recordOf(u)}
	return u, nil
}

func cidrs(blocks []string) []lodiav1alpha1.CIDR {
	out := make([]lodiav1alpha1.CIDR, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, lodiav1alpha1.CIDR(b))
	}
	return out
}

func credentialName(controlPlane string) string { return controlPlane + "." + component }

func (r *Reconciler) applyCredential(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane) error {
	credential := metadata(credentialKind, cluster.Namespace, credentialName(cluster.Name))
	spec := map[string]any{"access": string(lodiav1alpha1.ComponentAccessClusterAdmin)}
	settled, err := r.current(ctx, lcp, credential, spec)
	if err != nil || settled {
		return err
	}
	_, err = r.apply(ctx, cluster, lcp, credential, spec, map[string]any{"spec": spec})
	return err
}

// copySecrets says whether both Secrets of Cluster API's contract repeat the credential's.
func (r *Reconciler) copySecrets(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, cp *unstructured.Unstructured) (bool, []error) {
	issued := metadata(secretKind, cluster.Namespace, lodiav1alpha1.ComponentCredentialSecretName(credentialName(cluster.Name)))
	// A predecessor's Secret may still await the garbage collector.
	if err := r.Get(ctx, client.ObjectKeyFromObject(issued), issued); err != nil || !metav1.IsControlledBy(issued, cp) {
		return false, []error{client.IgnoreNotFound(err)}
	}
	var source *corev1.Secret
	var errs []error
	for _, c := range []struct {
		to             secret.Purpose
		toKey, fromKey string
	}{
		{secret.Kubeconfig, secret.KubeconfigDataName, lodiav1alpha1.ValueKey},
		{secret.ClusterCA, secret.TLSCrtDataName, lodiav1alpha1.CACertKey},
	} {
		copied := metadata(secretKind, cluster.Namespace, secret.Name(cluster.Name, c.to))
		if settled, err := r.current(ctx, lcp, copied, issued.ResourceVersion); err != nil || settled {
			errs = append(errs, err)
			continue
		}
		if source == nil {
			source = &corev1.Secret{}
			if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(issued), source); err != nil || !metav1.IsControlledBy(source, cp) {
				return false, append(errs, client.IgnoreNotFound(err))
			}
		}
		_, err := r.apply(ctx, cluster, lcp, copied, source.ResourceVersion, map[string]any{
			"type": string(clusterv1.ClusterSecretType),
			"data": map[string]any{c.toKey: base64.StdEncoding.EncodeToString(source.Data[c.fromKey])},
		})
		errs = append(errs, err)
	}
	return errors.Join(errs...) == nil, errs
}

// ownerFixes are the reasons of Lodia's Progressing for what the owner has to fix.
var ownerFixes = []string{lodiav1alpha1.ReasonUnsupported, lodiav1alpha1.ReasonFailed, lodiav1alpha1.ReasonMaintenanceFailed, lodiav1alpha1.ReasonTimeZoneUnsupported}

// awaited starts every reason of Lodia's for an input that it waits for, as its api/v1alpha1/conditions.go names them.
const awaited = "WaitingFor"

func report(cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, u *unstructured.Unstructured, secretsCopied bool) error {
	cp := &lodiav1alpha1.ControlPlane{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, cp); err != nil {
		return err
	}
	answers := clusterv1.APIEndpoint{Host: cp.Status.Endpoint.APIServer.Host, Port: cp.Status.Endpoint.APIServer.Port}
	if cp.Status.Endpoint != (lodiav1alpha1.EndpointStatus{}) {
		lcp.Spec.ControlPlaneEndpoint = answers
	}
	if secretsCopied && meta.IsStatusConditionTrue(cp.Status.Conditions, lodiav1alpha1.ConditionReady) {
		lcp.Status.Initialization.ControlPlaneInitialized = new(true)
	}
	if k := cp.Status.Kubernetes; k != nil && k.Version != "" {
		lcp.Status.Version = k.Version
		lcp.Status.Versions = []clusterv1.StatusVersion{{Version: k.Version}}
	}
	if err := conditions.SetMirrorConditionFromUnstructured(u, lcp, lodiav1alpha1.ConditionReachable,
		conditions.TargetConditionType(clusterv1.AvailableCondition), unreported(cp.Name, lodiav1alpha1.ConditionReachable)); err != nil {
		return err
	}
	rollingOut, err := conditions.NewMirrorConditionFromUnstructured(u, lodiav1alpha1.ConditionProgressing,
		conditions.TargetConditionType(clusterv1.RollingOutCondition), unreported(cp.Name, lodiav1alpha1.ConditionProgressing))
	if err != nil {
		return err
	}
	// Progressing is False also for a change that has stopped, and that one is not over.
	if rollingOut.Reason == lodiav1alpha1.ReasonFailed || rollingOut.Reason == lodiav1alpha1.ReasonMaintenanceFailed {
		rollingOut.Status = metav1.ConditionTrue
	}
	// From rest to such a stop and back Progressing stays False, so its transition time is not RollingOut's.
	rollingOut.LastTransitionTime = metav1.Time{}
	conditions.Set(lcp, *rollingOut)
	ready := meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionReady)
	if ready != nil && ready.ObservedGeneration == cp.Generation && ready.Status == metav1.ConditionFalse && !strings.HasPrefix(ready.Reason, awaited) {
		return conditions.SetMirrorConditionFromUnstructured(u, lcp, lodiav1alpha1.ConditionReady)
	}
	if callsElsewhere(cluster, lcp, answers) {
		conditions.Set(lcp, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionFalse, Reason: v1alpha1.EndpointMismatchReason,
			Message: fmt.Sprintf("spec.controlPlaneEndpoint of Cluster %s is %s, and the API answers at %s: new nodes call the wrong address",
				cluster.Name, cluster.Spec.ControlPlaneEndpoint, answers)})
		return nil
	}
	if p := meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionProgressing); p != nil && p.ObservedGeneration == cp.Generation &&
		p.Status == metav1.ConditionFalse && slices.Contains(ownerFixes, p.Reason) {
		conditions.Set(lcp, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionFalse, Reason: p.Reason, Message: p.Message})
		return nil
	}
	if ready == nil || ready.ObservedGeneration == cp.Generation {
		return conditions.SetMirrorConditionFromUnstructured(u, lcp, lodiav1alpha1.ConditionReady, unreported(cp.Name, lodiav1alpha1.ConditionReady))
	}
	conditions.Set(lcp, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionUnknown,
		Reason:  lodiav1alpha1.ReasonLatestGenerationNotObserved,
		Message: fmt.Sprintf("Ready of ControlPlane %s does not cover its last edit yet", cp.Name)})
	return nil
}

func unreported(name, conditionType string) conditions.FallbackCondition {
	return conditions.FallbackCondition{Status: metav1.ConditionUnknown, Reason: conditions.NotYetReportedReason,
		Message: fmt.Sprintf("waiting for Lodia to report %s of ControlPlane %s", conditionType, name)}
}

// callsElsewhere says whether new nodes, which call the Cluster's endpoint, miss the API server.
func callsElsewhere(cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, answers clusterv1.APIEndpoint) bool {
	told := cluster.Spec.ControlPlaneEndpoint
	if !told.IsValid() || !answers.IsValid() {
		return false
	}
	// Lodia's names are lowercase, and a node takes a name in any case, with or without the last dot.
	name, ip := strings.ToLower(strings.TrimSuffix(told.Host, ".")), net.ParseIP(told.Host)
	if name == answers.Host || ip != nil && ip.Equal(net.ParseIP(answers.Host)) {
		return told.Port != answers.Port
	}
	// Another name of certSANs is a way of the owner's own, whatever its port.
	return lcp.Spec.APIServer == nil || !slices.Contains(lcp.Spec.APIServer.CertSANs, lodiav1alpha1.Hostname(name))
}

func (r *Reconciler) refuseCopy(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, uid string) error {
	patchHelper, err := patch.NewHelper(lcp, r.Client)
	if err != nil {
		return err
	}
	setDown(lcp, v1alpha1.CopyOfAnotherObjectReason, fmt.Sprintf(
		"this is a copy of another LodiaControlPlane: %s names the UID %q, not its own, and no ControlPlane is built for it; remove the annotation to build a new, empty one",
		v1alpha1.UIDAnnotation, uid))
	setNotDeleting(lcp)
	return patchHelper.Patch(ctx, lcp, ownedConditions)
}

// docs/decisions/objects-of-another-controller-are-left-alone.md says why a lost ControlPlane is not made again.
func reportLost(lcp *v1alpha1.LodiaControlPlane, name string) {
	setDown(lcp, v1alpha1.ControlPlaneNotFoundReason, fmt.Sprintf(
		"ControlPlane %s is gone, and a new one would be empty, so none is made: delete the Cluster and create it anew, from a Backup if there is one", name))
}

func setDown(lcp *v1alpha1.LodiaControlPlane, reason, message string) {
	for _, conditionType := range []string{clusterv1.ReadyCondition, clusterv1.AvailableCondition, clusterv1.RollingOutCondition} {
		conditions.Set(lcp, metav1.Condition{Type: conditionType, Status: metav1.ConditionFalse, Reason: reason, Message: message})
	}
}

func reportWriteError(lcp *v1alpha1.LodiaControlPlane, errs ...error) error {
	reason := v1alpha1.RefusedReason
	var messages []string
	for _, err := range errs {
		if elsewhere, ok := errors.AsType[*controlledElsewhereError](err); ok {
			reason = v1alpha1.ObjectsControlledElsewhereReason
			messages = append(messages, elsewhere.Error())
		} else if answer, ok := refusal(err); ok {
			if write, ok := errors.AsType[*applyError](err); ok {
				answer = fmt.Sprintf("the API server refuses %s %s: %s", write.kind, write.name, answer)
			}
			messages = append(messages, answer)
		}
	}
	if len(messages) > 0 {
		conditions.Set(lcp, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionFalse, Reason: reason, Message: strings.Join(messages, "; ")})
	}
	return errors.Join(errs...)
}

// An applyError names the object of a failed apply, which the denial of a webhook does not.
type applyError struct {
	kind, name string
	err        error
}

func (e *applyError) Error() string { return fmt.Sprintf("apply %s %s: %v", e.kind, e.name, e.err) }

func (e *applyError) Unwrap() error { return e.err }

// refusal is the API server's answer to err's request in one line, if the request itself is what it refuses.
func refusal(err error) (string, bool) {
	status, ok := errors.AsType[*apierrors.StatusError](err)
	if !ok {
		return "", false
	}
	answer := status.ErrStatus
	if answer.Code < http.StatusBadRequest || answer.Code >= http.StatusInternalServerError ||
		slices.Contains([]int32{http.StatusUnauthorized, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests}, answer.Code) {
		return "", false
	}
	// The API server lists the causes in a random order, and a text that differs at each try would be a status write each time:
	// https://github.com/kubernetes/apiextensions-apiserver/blob/v0.37.3/pkg/apiserver/schema/cel/validation.go#L844-L861
	message := answer.Message
	if object, _, listed := strings.Cut(message, " is invalid: ["); listed && answer.Details != nil && len(answer.Details.Causes) > 1 {
		causes := make([]string, 0, len(answer.Details.Causes))
		for _, c := range answer.Details.Causes {
			causes = append(causes, c.Field+": "+c.Message)
		}
		slices.Sort(causes)
		message = object + " is invalid: [" + strings.Join(causes, ", ") + "]"
	}
	return strings.Join(strings.Fields(message), " "), true
}

type controlledElsewhereError struct {
	object client.Object
}

func (e *controlledElsewhereError) Error() string {
	kind := e.object.GetObjectKind().GroupVersionKind().Kind
	if owner := metav1.GetControllerOf(e.object); owner != nil {
		return fmt.Sprintf("%s %s is controlled by %s %s (UID %s), and the provider leaves it alone", kind, e.object.GetName(), owner.Kind, owner.Name, owner.UID)
	}
	return fmt.Sprintf("%s %s has no controller, and the provider leaves it alone", kind, e.object.GetName())
}

func (r *Reconciler) reconcileDelete(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane) error {
	cp := controlPlane(cluster.Namespace, cluster.Name)
	_, err := r.current(ctx, lcp, cp, nil)
	var elsewhere *controlledElsewhereError
	switch {
	case errors.As(err, &elsewhere):
		completeDeletion(ctx, lcp, cp, elsewhere.Error())
		return nil
	case err != nil:
		return reportDeletionError(lcp, cp, err)
	case cp.GetUID() == "":
		completeDeletion(ctx, lcp, cp, "no ControlPlane is left")
		return nil
	}
	if cp.GetDeletionTimestamp().IsZero() {
		uid := cp.GetUID()
		// docs/decisions/a-controlplane-is-confirmed-only-for-its-clusters-deletion.md says why.
		switch {
		case !cluster.DeletionTimestamp.IsZero():
			if err := r.confirm(ctx, cp); err != nil {
				return reportDeletionError(lcp, cp, err)
			}
		// No retry: the deletion of the Cluster, or a confirmation by hand, is an event that starts the next pass.
		case !isConfirmed(cp):
			keepFromTheCollector(lcp)
			setDeleting(lcp, v1alpha1.DeletionNotConfirmedReason, fmt.Sprintf(
				"ControlPlane %s still runs, since Cluster %s is not being deleted: pause the Cluster now, as Cluster API drains no machine that it removes meanwhile; to keep the cluster, hand the ControlPlane over to a new LodiaControlPlane; to end it, unpause and delete the Cluster",
				cp.GetName(), cluster.Name))
			return nil
		}
		switch err := r.Delete(ctx, cp, client.Preconditions{UID: &uid}); {
		case err == nil:
			ctrl.LoggerFrom(ctx).Info("asked Lodia to delete the ControlPlane", "controlPlane", klog.KObj(cp))
		case !apierrors.IsNotFound(err):
			return reportDeletionError(lcp, cp, err)
		}
	}
	setDeleting(lcp, v1alpha1.WaitingForControlPlaneDeletionReason, waitingFor(cp))
	return nil
}

func (r *Reconciler) reconcileDeleteWithoutCluster(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, clusterIsGone bool) (reterr error) {
	// Without the owner reference the Cluster may still exist, and whether it is paused is not known here: Paused then stays as it is.
	if clusterIsGone || annotations.HasPaused(lcp) {
		if isPaused, requeue, err := paused.EnsurePausedCondition(ctx, r.Client, nil, lcp); err != nil || isPaused || requeue {
			return err
		}
	}
	// Made after the pause, as in Reconcile.
	patchHelper, err := patch.NewHelper(lcp, r.Client)
	if err != nil {
		return err
	}
	defer func() {
		reterr = errors.Join(reterr, patchHelper.Patch(ctx, lcp, ownedConditions))
	}()

	if !clusterIsGone && controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
		keepFromTheCollector(lcp)
		setDeleting(lcp, v1alpha1.WaitingForOwnerReferenceReason,
			"the LodiaControlPlane names no Cluster as its owner, so the provider deletes nothing; Cluster API writes the owner reference again while the Cluster exists and is not paused")
		return nil
	}
	cp := controlPlane(lcp.Namespace, ownerClusterName(lcp))
	if clusterIsGone {
		// Once this object is gone, the garbage collector deletes the ControlPlane, and Lodia admits that only when confirmed.
		// A confirmation after the refusal would not wake the collector.
		if err := r.confirmTheGoneClustersControlPlane(ctx, lcp, cp); err != nil {
			return reportDeletionError(lcp, cp, err)
		}
	}
	completeDeletion(ctx, lcp, cp, "the Cluster is gone")
	return nil
}

// While a LodiaControlPlane is deleted in the foreground, the garbage collector asks for the delete of its ControlPlane again and again.
// Without the finalizer of that deletion it leaves the ControlPlane alone:
// https://github.com/kubernetes/kubernetes/blob/v1.37.3/pkg/controller/garbagecollector/garbagecollector.go#L480-L484
// The provider's own finalizer still holds the LodiaControlPlane, so whoever deleted it waits as before.
func keepFromTheCollector(lcp *v1alpha1.LodiaControlPlane) {
	if controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
		controllerutil.RemoveFinalizer(lcp, metav1.FinalizerDeleteDependents)
	}
}

// Conditions are written only while another finalizer holds the object.
// The patch helper sends them before the finalizer's removal, and that write starts a pass that fails on an object already gone.
func completeDeletion(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, cp *unstructured.Unstructured, reason string) {
	if controllerutil.RemoveFinalizer(lcp, v1alpha1.Finalizer) {
		ctrl.LoggerFrom(ctx).Info("releasing the LodiaControlPlane", "controlPlane", klog.KObj(cp), "reason", reason)
	}
	if len(lcp.Finalizers) > 0 {
		setDeleting(lcp, clusterv1.DeletionCompletedReason, "Deletion completed")
	}
}

// Only a Ready that says Deleting tells of the deletion.
// It counts at any generation, so that an edit meanwhile does not make the message flap.
func waitingFor(cp *unstructured.Unstructured) string {
	if !cp.GetDeletionTimestamp().IsZero() {
		lodia := &lodiav1alpha1.ControlPlane{}
		if runtime.DefaultUnstructuredConverter.FromUnstructured(cp.Object, lodia) == nil {
			if ready := meta.FindStatusCondition(lodia.Status.Conditions, lodiav1alpha1.ConditionReady); ready != nil && ready.Reason == lodiav1alpha1.ReasonDeleting {
				return fmt.Sprintf("ControlPlane %s/%s: %s", cp.GetNamespace(), cp.GetName(), ready.Message)
			}
		}
	}
	return fmt.Sprintf("waiting for ControlPlane %s/%s to be deleted", cp.GetNamespace(), cp.GetName())
}

func setNotDeleting(lcp *v1alpha1.LodiaControlPlane) {
	conditions.Set(lcp, metav1.Condition{Type: clusterv1.DeletingCondition, Status: metav1.ConditionFalse, Reason: clusterv1.NotDeletingReason})
}

func setDeleting(lcp *v1alpha1.LodiaControlPlane, reason, message string) {
	setDown(lcp, clusterv1.DeletingReason, deletingMessage)
	conditions.Set(lcp, metav1.Condition{Type: clusterv1.DeletingCondition, Status: metav1.ConditionTrue, Reason: reason, Message: message})
}

// The owner can mend what the API server refuses, so the message quotes it.
// Any other error stays in the log, since its text may differ at each try.
func reportDeletionError(lcp *v1alpha1.LodiaControlPlane, cp *unstructured.Unstructured, err error) error {
	if answer, ok := refusal(err); ok {
		setDeleting(lcp, v1alpha1.RefusedReason, fmt.Sprintf("the API server refuses the deletion of ControlPlane %s: %s", cp.GetName(), answer))
	} else {
		setDeleting(lcp, clusterv1.InternalErrorReason, fmt.Sprintf("ControlPlane %s is not deleted yet: the provider tries again, and its log has the reason", cp.GetName()))
	}
	return err
}

func (r *Reconciler) confirmTheGoneClustersControlPlane(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, cp *unstructured.Unstructured) error {
	_, err := r.current(ctx, lcp, cp, nil)
	var elsewhere *controlledElsewhereError
	switch {
	case errors.As(err, &elsewhere):
		return nil
	case err != nil:
		return err
	case cp.GetUID() == "" || !cp.GetDeletionTimestamp().IsZero():
		return nil
	}
	// The cache lags behind, and a confirmation ends the cluster.
	// A Cluster of this name counts whatever its UID, as it does once the cache shows it.
	switch err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(cp), &clusterv1.Cluster{}); {
	case err == nil:
		return fmt.Errorf("the API server has Cluster %s, which the cache does not show", cp.GetName())
	case !apierrors.IsNotFound(err):
		return err
	}
	return r.confirm(ctx, cp)
}

// util.GetOwnerCluster looks the Cluster up by this reference, and returns no name once the Cluster is gone.
func ownerClusterName(lcp *v1alpha1.LodiaControlPlane) string {
	for _, ref := range lcp.OwnerReferences {
		if gv, err := schema.ParseGroupVersion(ref.APIVersion); err == nil && ref.Kind == "Cluster" && gv.Group == clusterv1.GroupVersion.Group {
			return ref.Name
		}
	}
	return ""
}

// The patch carries the UID that the pass read: a ControlPlane created since under the same name refuses it as a change of its UID.
func (r *Reconciler) confirm(ctx context.Context, cp *unstructured.Unstructured) error {
	confirmation, err := json.Marshal(map[string]any{"metadata": map[string]any{
		"uid":         cp.GetUID(),
		"annotations": map[string]string{lodiav1alpha1.DeletionConfirmedAnnotation: "true"},
	}})
	if err != nil {
		return err
	}
	alreadyConfirmed := isConfirmed(cp)
	if err := r.Patch(ctx, cp, client.RawPatch(types.MergePatchType, confirmation)); err != nil {
		return err
	}
	if !alreadyConfirmed {
		ctrl.LoggerFrom(ctx).Info("confirmed the deletion of the ControlPlane", "controlPlane", klog.KObj(cp))
	}
	return nil
}

func isConfirmed(cp *unstructured.Unstructured) bool {
	return cp.GetAnnotations()[lodiav1alpha1.DeletionConfirmedAnnotation] == "true"
}
