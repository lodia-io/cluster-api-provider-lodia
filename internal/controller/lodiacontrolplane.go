// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

// Package controller keeps one Lodia ControlPlane for each LodiaControlPlane, and reports it to Cluster API.
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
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
	"sigs.k8s.io/controller-runtime/pkg/predicate"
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

var ownedConditions = patch.WithOwnedConditions{Conditions: []string{clusterv1.ReadyCondition, clusterv1.AvailableCondition, clusterv1.DeletingCondition}}

// The Cluster's ControlPlaneAvailable mirrors Available, and must not change with each step of a deletion: only Deleting says the step.
const deletingMessage = "the LodiaControlPlane is being deleted: its condition Deleting says what it waits for"

type Reconciler struct {
	client.Client

	// APIReader reads past the cache, which lags behind, and keeps of Secrets only Lodia's and only their metadata.
	APIReader client.Reader

	sent memory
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
	lodias, err := labels.NewRequirement(lodiav1alpha1.ControlPlaneLabel, selection.Exists, nil)
	if err != nil {
		return ctrl.Options{}, err
	}
	cacheOptions := cache.Options{ByObject: map[client.Object]cache.ByObject{
		&corev1.Secret{}: {Label: labels.NewSelector().Add(*lodias)},
	}}
	cacheOptions.SyncPeriod = &c.SyncPeriod
	cacheOptions.ReaderFailOnMissingInformer = true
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
	}, nil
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
		// A ControlPlane, its Secrets and the credential carry no watch-filter label, so the Cluster's counts.
		if c.WatchFilterValue != "" && !capilabels.HasWatchLabel(cluster, c.WatchFilterValue) {
			return nil
		}
		return lodiaControlPlaneOf(cluster)
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named(Name).
		WithOptions(ControllerOptions(c)).
		For(&v1alpha1.LodiaControlPlane{}, builder.WithPredicates(watched)).
		Watches(&clusterv1.Cluster{},
			handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
				return lodiaControlPlaneOf(o.(*clusterv1.Cluster))
			}),
			builder.WithPredicates(watched, predicate.GenerationChangedPredicate{})).
		Watches(&lodiav1alpha1.ControlPlane{},
			handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
				return forCluster(ctx, o.GetNamespace(), o.GetName())
			}),
			builder.WithPredicates(readsChanged())).
		Watches(&lodiav1alpha1.ComponentCredential{},
			handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
				cp, _, _ := strings.Cut(o.GetName(), ".")
				if o.GetName() != credentialName(cp) {
					return nil
				}
				return forCluster(ctx, o.GetNamespace(), cp)
			}),
			builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		WatchesMetadata(&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
				cp := o.GetLabels()[lodiav1alpha1.ControlPlaneLabel]
				if o.GetName() != lodiav1alpha1.ComponentCredentialSecretName(credentialName(cp)) && o.GetName() != lodiav1alpha1.CABundleSecret.Name(cp) {
					return nil
				}
				return forCluster(ctx, o.GetNamespace(), cp)
			})).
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
	if err := r.Get(ctx, req.NamespacedName, lcp); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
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

	current, err := r.current(ctx, lcp, controlPlaneKind, cluster.Name)
	if err != nil {
		return reportWriteError(lcp, err)
	}
	if current == nil {
		initialized, err := r.initialized(ctx, lcp)
		if err != nil {
			return err
		}
		if initialized {
			reportLost(lcp, cluster.Name)
			return nil
		}
	}

	cp, applyErr := r.applyControlPlane(ctx, cluster, lcp, current)
	if applyErr != nil {
		cp = current
	}
	if cp == nil {
		return reportWriteError(lcp, applyErr)
	}
	credentialErr := r.applyCredential(ctx, cluster, lcp)
	copied, copyErr := r.copySecrets(ctx, cluster, lcp, cp)
	copyErr = errors.Join(credentialErr, copyErr)
	if err := report(lcp, cp, copied); err != nil {
		return errors.Join(err, applyErr, copyErr)
	}
	return errors.Join(reportWriteError(lcp, copyErr), reportWriteError(lcp, applyErr))
}

// The patch is locked on the resourceVersion that the pass read.
// From a cache that lags behind, an unlocked one could replace the UID that a copy carries with the copy's own, and the next pass would trust it.
// lcp stays as it was read, so that the deferred patch does not send the annotations again.
func (r *Reconciler) annotate(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, written map[string]string) error {
	annotated := lcp.DeepCopy()
	annotations.AddAnnotations(annotated, written)
	return r.Patch(ctx, annotated, client.MergeFromWithOptions(lcp, client.MergeFromWithOptimisticLock{}))
}

func (r *Reconciler) current(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, kind schema.GroupVersionKind, name string) (*unstructured.Unstructured, error) {
	current := &unstructured.Unstructured{}
	current.SetGroupVersionKind(kind)
	switch err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: lcp.Namespace, Name: name}, current); {
	case apierrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, err
	case !metav1.IsControlledBy(current, lcp):
		return nil, &controlledElsewhereError{object: current}
	}
	return current, nil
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

func (r *Reconciler) applyControlPlane(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, current *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	spec, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&lcp.Spec)
	if err != nil {
		return nil, err
	}
	delete(spec, "controlPlaneEndpoint")
	network := cluster.Spec.ClusterNetwork
	spec["networking"], err = runtime.DefaultUnstructuredConverter.ToUnstructured(&lodiav1alpha1.Networking{
		ServiceCIDRs:  cidrs(network.Services.CIDRBlocks),
		PodCIDRs:      cidrs(network.Pods.CIDRBlocks),
		ClusterDomain: lodiav1alpha1.Hostname(network.ServiceDomain),
	})
	if err != nil {
		return nil, err
	}

	cp := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	cp.SetGroupVersionKind(controlPlaneKind)
	cp.SetName(cluster.Name)
	if current != nil {
		// With the UID, a ControlPlane gone since the read fails the apply instead of being created anew.
		cp.SetUID(current.GetUID())
	}
	sent, err := r.applyOwned(ctx, cluster, lcp, cp, current)
	switch {
	case err != nil:
		return nil, err
	case !sent:
		return current, nil
	}
	return cp, nil
}

// The generation moves with a change of the spec and not with Lodia's status writes.
// The label and the owner reference are no part of it, so they are checked as read.
func (r *Reconciler) applyOwned(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, u, current *unstructured.Unstructured) (bool, error) {
	u.SetNamespace(cluster.Namespace)
	u.SetLabels(map[string]string{clusterv1.ClusterNameLabel: cluster.Name})
	u.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(lcp, v1alpha1.GroupVersion.WithKind("LodiaControlPlane"))})
	hash, err := fingerprint(u)
	if err != nil {
		return false, err
	}
	key := u.GetKind() + "/" + u.GetNamespace() + "/" + u.GetName()
	if current != nil && stands(current, u) && r.sent.known(key, objectState(current, hash)) {
		return false, nil
	}
	if err := r.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), client.FieldOwner(FieldManager), client.ForceOwnership); err != nil {
		r.sent.forget(key)
		return false, err
	}
	r.sent.remember(key, objectState(u, hash))
	return true, nil
}

func stands(current, applied *unstructured.Unstructured) bool {
	return current.GetLabels()[clusterv1.ClusterNameLabel] == applied.GetLabels()[clusterv1.ClusterNameLabel] &&
		slices.ContainsFunc(current.GetOwnerReferences(), func(o metav1.OwnerReference) bool {
			return apiequality.Semantic.DeepEqual(o, applied.GetOwnerReferences()[0])
		})
}

func objectState(u *unstructured.Unstructured, hash string) string {
	return strings.Join([]string{string(u.GetUID()), strconv.FormatInt(u.GetGeneration(), 10), hash}, " ")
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
	credential := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"access": string(lodiav1alpha1.ComponentAccessClusterAdmin)}}}
	credential.SetGroupVersionKind(credentialKind)
	credential.SetName(credentialName(cluster.Name))
	current, err := r.current(ctx, lcp, credentialKind, credential.GetName())
	if err != nil {
		return err
	}
	_, err = r.applyOwned(ctx, cluster, lcp, credential, current)
	return err
}

type secretCopy struct {
	from, fromKey string
	to            secret.Purpose
	toKey         string
}

func (r *Reconciler) copySecrets(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, cp *unstructured.Unstructured) (bool, error) {
	copies := []secretCopy{
		{lodiav1alpha1.ComponentCredentialSecretName(credentialName(cluster.Name)), lodiav1alpha1.ValueKey, secret.Kubeconfig, secret.KubeconfigDataName},
		{lodiav1alpha1.CABundleSecret.Name(cluster.Name), lodiav1alpha1.CACertKey, secret.ClusterCA, secret.TLSCrtDataName},
	}
	applied := 0
	var errs []error
	for _, c := range copies {
		copied, err := r.copySecret(ctx, cluster, lcp, cp, c)
		if err != nil {
			errs = append(errs, err)
		}
		if copied {
			applied++
		}
	}
	return applied == len(copies), errors.Join(errs...)
}

// The data of the source is read only when its metadata in the cache is not what the last copy was made from.
// The copy is read past the cache, which holds no Secret without Lodia's label.
func (r *Reconciler) copySecret(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, cp *unstructured.Unstructured, c secretCopy) (bool, error) {
	name := secret.Name(cluster.Name, c.to)
	key := secretKind.Kind + "/" + cluster.Namespace + "/" + name
	var live *corev1.Secret
	from, watched := r.watched(ctx, client.ObjectKey{Namespace: cluster.Namespace, Name: c.from})
	if !watched || !metav1.IsControlledBy(from, cp) {
		var err error
		if live, err = r.source(ctx, cluster.Namespace, c, cp); live == nil {
			return false, err
		}
		from = live
	}
	existing, err := r.current(ctx, lcp, secretKind, name)
	if err != nil {
		return false, err
	}
	if existing != nil && r.sent.known(key, copyState(lcp, cp, from, existing.GetUID(), existing.GetResourceVersion())) {
		return true, nil
	}
	if live == nil {
		if live, err = r.source(ctx, cluster.Namespace, c, cp); live == nil {
			return false, err
		}
	}
	written, err := r.applySecret(ctx, cluster, lcp, name, map[string][]byte{c.toKey: live.Data[c.fromKey]})
	if err != nil {
		r.sent.forget(key)
		return false, err
	}
	r.sent.remember(key, copyState(lcp, cp, live, ptr.Deref(written.UID, ""), ptr.Deref(written.ResourceVersion, "")))
	return true, nil
}

func (r *Reconciler) watched(ctx context.Context, key client.ObjectKey) (metav1.Object, bool) {
	metadata := &metav1.PartialObjectMetadata{TypeMeta: metav1.TypeMeta{APIVersion: secretKind.GroupVersion().String(), Kind: secretKind.Kind}}
	if err := r.Get(ctx, key, metadata); err != nil {
		return nil, false
	}
	return metadata, true
}

// It returns no Secret and no error when there is nothing to copy.
func (r *Reconciler) source(ctx context.Context, namespace string, c secretCopy, cp *unstructured.Unstructured) (*corev1.Secret, error) {
	source := &corev1.Secret{}
	if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: c.from}, source); apierrors.IsNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	// A predecessor's Secret may still await the garbage collector, and an empty one would blank the last good copy.
	if !metav1.IsControlledBy(source, cp) || len(source.Data[c.fromKey]) == 0 {
		return nil, nil
	}
	return source, nil
}

func copyState(lcp *v1alpha1.LodiaControlPlane, cp *unstructured.Unstructured, source metav1.Object, copyUID types.UID, copyVersion string) string {
	return strings.Join([]string{string(lcp.UID), string(cp.GetUID()), string(source.GetUID()), source.GetResourceVersion(), string(copyUID), copyVersion}, " ")
}

func (r *Reconciler) applySecret(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, name string, data map[string][]byte) (*corev1ac.SecretApplyConfiguration, error) {
	owner := metav1.NewControllerRef(lcp, v1alpha1.GroupVersion.WithKind("LodiaControlPlane"))
	written := corev1ac.Secret(name, cluster.Namespace).
		WithLabels(map[string]string{clusterv1.ClusterNameLabel: cluster.Name}).
		WithOwnerReferences(metav1ac.OwnerReference().
			WithAPIVersion(owner.APIVersion).WithKind(owner.Kind).WithName(owner.Name).WithUID(owner.UID).
			WithController(true).WithBlockOwnerDeletion(true)).
		WithType(clusterv1.ClusterSecretType).
		WithData(data)
	return written, r.Apply(ctx, written, client.FieldOwner(FieldManager), client.ForceOwnership)
}

// ownerFixes are the reasons of Lodia's Progressing for what the owner has to fix.
var ownerFixes = []string{lodiav1alpha1.ReasonUnsupported, lodiav1alpha1.ReasonFailed, lodiav1alpha1.ReasonMaintenanceFailed, lodiav1alpha1.ReasonTimeZoneUnsupported}

// awaited starts every reason of Lodia's for an input that it waits for, as its api/v1alpha1/conditions.go names them.
const awaited = "WaitingFor"

func report(lcp *v1alpha1.LodiaControlPlane, u *unstructured.Unstructured, secretsCopied bool) error {
	cp := &lodiav1alpha1.ControlPlane{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, cp); err != nil {
		return err
	}
	if e := cp.Status.Endpoint; e != (lodiav1alpha1.EndpointStatus{}) {
		lcp.Spec.ControlPlaneEndpoint = clusterv1.APIEndpoint{Host: e.APIServer.Host, Port: e.APIServer.Port}
	}
	if secretsCopied && meta.IsStatusConditionTrue(cp.Status.Conditions, lodiav1alpha1.ConditionReady) {
		lcp.Status.Initialization.ControlPlaneInitialized = new(true)
	}
	if k := cp.Status.Kubernetes; k != nil && k.Version != "" {
		lcp.Status.Version = k.Version
		lcp.Status.Versions = []clusterv1.StatusVersion{{Version: k.Version}}
	}
	if err := conditions.SetMirrorConditionFromUnstructured(u, lcp, lodiav1alpha1.ConditionReachable,
		conditions.TargetConditionType(clusterv1.AvailableCondition)); err != nil {
		return err
	}
	ready := meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionReady)
	if ready != nil && ready.ObservedGeneration == cp.Generation && ready.Status == metav1.ConditionFalse && !strings.HasPrefix(ready.Reason, awaited) {
		return conditions.SetMirrorConditionFromUnstructured(u, lcp, lodiav1alpha1.ConditionReady)
	}
	if p := meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionProgressing); p != nil && p.ObservedGeneration == cp.Generation &&
		p.Status == metav1.ConditionFalse && slices.Contains(ownerFixes, p.Reason) {
		conditions.Set(lcp, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionFalse, Reason: p.Reason, Message: p.Message})
		return nil
	}
	if ready == nil || ready.ObservedGeneration == cp.Generation {
		return conditions.SetMirrorConditionFromUnstructured(u, lcp, lodiav1alpha1.ConditionReady)
	}
	conditions.Set(lcp, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionUnknown,
		Reason:  lodiav1alpha1.ReasonLatestGenerationNotObserved,
		Message: fmt.Sprintf("ControlPlane %s reports Ready for generation %d of %d", cp.Name, ready.ObservedGeneration, cp.Generation)})
	return nil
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
	setDown(lcp, v1alpha1.ControlPlaneNotFoundReason, fmt.Sprintf("ControlPlane %s is gone and is not recreated: delete the Cluster to start over", name))
}

func setDown(lcp *v1alpha1.LodiaControlPlane, reason, message string) {
	for _, conditionType := range []string{clusterv1.ReadyCondition, clusterv1.AvailableCondition} {
		conditions.Set(lcp, metav1.Condition{Type: conditionType, Status: metav1.ConditionFalse, Reason: reason, Message: message})
	}
}

func reportWriteError(lcp *v1alpha1.LodiaControlPlane, err error) error {
	var elsewhere *controlledElsewhereError
	switch {
	case errors.As(err, &elsewhere):
		conditions.Set(lcp, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionFalse,
			Reason: v1alpha1.ObjectsControlledElsewhereReason, Message: err.Error()})
	case apierrors.IsInvalid(err) || apierrors.IsForbidden(err):
		conditions.Set(lcp, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionFalse,
			Reason: v1alpha1.RefusedReason, Message: err.Error()})
	}
	return err
}

type controlledElsewhereError struct {
	object *unstructured.Unstructured
}

func (e *controlledElsewhereError) Error() string {
	if owner := metav1.GetControllerOf(e.object); owner != nil {
		return fmt.Sprintf("%s %s is controlled by %s %s (uid %s)", e.object.GetKind(), e.object.GetName(), owner.Kind, owner.Name, owner.UID)
	}
	return fmt.Sprintf("%s %s exists without a controller", e.object.GetKind(), e.object.GetName())
}

func (r *Reconciler) reconcileDelete(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane) error {
	cp, err := r.current(ctx, lcp, controlPlaneKind, cluster.Name)
	var elsewhere *controlledElsewhereError
	switch {
	case cp == nil && (err == nil || errors.As(err, &elsewhere)):
		completeDeletion(lcp)
		return nil
	case err != nil:
		return reportDeletionError(lcp, err)
	}
	if cp.GetDeletionTimestamp().IsZero() {
		uid := cp.GetUID()
		// docs/decisions/a-controlplane-is-confirmed-only-for-its-clusters-deletion.md says why.
		if !cluster.DeletionTimestamp.IsZero() {
			if err := r.confirm(ctx, cp); err != nil {
				return reportDeletionError(lcp, err)
			}
		}
		switch err := r.Delete(ctx, cp, client.Preconditions{UID: &uid}); {
		// No retry: the deletion of the Cluster, or a confirmation by hand, is an event that starts the next pass.
		case apierrors.IsForbidden(err) && cluster.DeletionTimestamp.IsZero():
			setDeleting(lcp, v1alpha1.DeletionNotConfirmedReason, fmt.Sprintf(
				"ControlPlane %s is not deleted, since the provider confirms its delete only while Cluster %s is being deleted: delete the Cluster, or confirm the ControlPlane by hand; the API server answered: %v",
				cp.GetName(), cluster.Name, err))
			return nil
		case err != nil && !apierrors.IsNotFound(err):
			return reportDeletionError(lcp, err)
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
		setDeleting(lcp, v1alpha1.WaitingForOwnerReferenceReason, fmt.Sprintf(
			"the owner reference to the Cluster is missing, and the provider deletes nothing without it: Cluster API writes it again while the Cluster exists and is not paused; if the Cluster is gone, confirm the delete of its ControlPlane by hand with the annotation %s=true, and remove the finalizer %s",
			lodiav1alpha1.DeletionConfirmedAnnotation, v1alpha1.Finalizer))
		return nil
	}
	if clusterIsGone {
		// Once this object is gone, the garbage collector deletes the ControlPlane, and Lodia admits that only when confirmed.
		// A confirmation after the refusal would not wake the collector.
		if err := r.confirmTheGoneClustersControlPlane(ctx, lcp); err != nil {
			return reportDeletionError(lcp, err)
		}
	}
	completeDeletion(lcp)
	return nil
}

// Conditions are written only while another finalizer holds the object.
// The patch helper sends them before the finalizer's removal, and that write starts a pass that fails on an object already gone.
func completeDeletion(lcp *v1alpha1.LodiaControlPlane) {
	controllerutil.RemoveFinalizer(lcp, v1alpha1.Finalizer)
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

// The owner can mend what the API server refuses, so the message quotes it; any other error stays in the log.
func reportDeletionError(lcp *v1alpha1.LodiaControlPlane, err error) error {
	if apierrors.IsForbidden(err) || apierrors.IsInvalid(err) {
		setDeleting(lcp, v1alpha1.RefusedReason, err.Error())
	} else {
		setDeleting(lcp, clusterv1.InternalErrorReason, "Please check controller logs for errors")
	}
	return err
}

func (r *Reconciler) confirmTheGoneClustersControlPlane(ctx context.Context, lcp *v1alpha1.LodiaControlPlane) error {
	cp, err := r.current(ctx, lcp, controlPlaneKind, ownerClusterName(lcp))
	var elsewhere *controlledElsewhereError
	switch {
	case errors.As(err, &elsewhere):
		return nil
	case err != nil:
		return err
	case cp == nil || !cp.GetDeletionTimestamp().IsZero():
		return nil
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
	return r.Patch(ctx, cp, client.RawPatch(types.MergePatchType, confirmation))
}
