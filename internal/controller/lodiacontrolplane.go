// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

// Package controller is the LodiaControlPlane controller: it keeps one Lodia
// ControlPlane for each LodiaControlPlane and reports it to Cluster API.
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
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
)

// +kubebuilder:rbac:groups=controlplane.lodia.io,resources=lodiacontrolplanes,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=controlplane.lodia.io,resources=lodiacontrolplanes/status,verbs=patch
// +kubebuilder:rbac:groups=controlplane.lodia.io,resources=lodiacontrolplanes/finalizers,verbs=update
// +kubebuilder:rbac:groups=lodia.io,resources=controlplanes,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups=cluster.x-k8s.io,resources=clusters,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;patch
// +kubebuilder:rbac:groups=authentication.k8s.io,resources=tokenreviews,verbs=create
// +kubebuilder:rbac:groups=authorization.k8s.io,resources=subjectaccessreviews,verbs=create

var ownedConditions = patch.WithOwnedConditions{Conditions: []string{clusterv1.ReadyCondition, clusterv1.AvailableCondition, clusterv1.DeletingCondition}}

// deletingMessage is what Ready and Available say during a deletion, so that
// the cause lives in Deleting alone and the Cluster's ControlPlaneAvailable,
// which mirrors Available, does not change with each step.
const deletingMessage = "the LodiaControlPlane is being deleted: its condition Deleting says what it waits for"

type Reconciler struct {
	client.Client

	// APIReader reads the ControlPlane, the Secrets and, in initialized, the
	// LodiaControlPlane from the API server: the cache holds no Secret data, and
	// a predecessor's object may be outside it.
	APIReader client.Reader
}

// Scheme holds the kinds the controller reads and writes.
func Scheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(clusterv1.AddToScheme(scheme))
	utilruntime.Must(lodiav1alpha1.AddToScheme(scheme))
	utilruntime.Must(v1alpha1.AddToScheme(scheme))
	return scheme
}

// Config is what the manager's flags set.
type Config struct {
	Namespace string
	// WatchFilterValue is the value of the label cluster.x-k8s.io/watch-filter
	// that a Cluster and a LodiaControlPlane need to be reconciled; empty
	// reconciles all.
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

// ManagerOptions are the manager's: leader-elected on request, with the
// diagnostics served as Cluster API's util/flags serves them, and a cache
// limited to Config.Namespace.
func ManagerOptions(c Config) (ctrl.Options, error) {
	lodias, err := labels.NewRequirement(lodiav1alpha1.ControlPlaneLabel, selection.Exists, nil)
	if err != nil {
		return ctrl.Options{}, err
	}
	// The cache keeps of Secrets only Lodia's, and only their metadata, which
	// is all the controller watches.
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

// NewManager builds the manager from c, with the given changes to its options,
// and registers on it the controller, from the same c, and the probes, so that
// the binary and the tests build it in one way.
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

// ControllerOptions run Config.Concurrency workers, which keep one tenant's
// blocked write from holding up the others, and bound a pass.
func ControllerOptions(c Config) controller.Options {
	return controller.Options{MaxConcurrentReconciles: c.Concurrency, ReconciliationTimeout: time.Minute}
}

// SetupWithManager filters by Config.WatchFilterValue the events of the
// LodiaControlPlane and the Cluster; the events of the ControlPlane and the
// Secrets carry no such label, so their map functions check the Cluster's.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager, c Config) error {
	watched := predicates.ResourceHasFilterLabel(mgr.GetScheme(), mgr.GetLogger().WithValues("controller", Name), c.WatchFilterValue)
	forCluster := func(ctx context.Context, namespace, name string) []reconcile.Request {
		cluster := &clusterv1.Cluster{}
		if err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, cluster); err != nil {
			return nil
		}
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
			})).
		WatchesMetadata(&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
				cp := o.GetLabels()[lodiav1alpha1.ControlPlaneLabel]
				if o.GetName() != lodiav1alpha1.AdminKubeconfigSecret.Name(cp) && o.GetName() != lodiav1alpha1.CABundleSecret.Name(cp) {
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
	// A copy that clusterctl's move or a restore left keeps its source's UID
	// annotation, and is refused before the pass does anything else, block-move
	// included; a deleting one is not, so that its finalizer can go.
	if uid, ok := lcp.Annotations[v1alpha1.UIDAnnotation]; ok && uid != string(lcp.UID) && lcp.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.refuseCopy(ctx, lcp, uid)
	}
	cluster, err := util.GetOwnerCluster(ctx, r.Client, lcp.ObjectMeta)
	clusterIsGone := apierrors.IsNotFound(err)
	if !lcp.DeletionTimestamp.IsZero() && cluster == nil && (err == nil || clusterIsGone) {
		return ctrl.Result{}, r.reconcileDeleteWithoutCluster(ctx, lcp, clusterIsGone)
	}
	// Without the owner reference the pass waits for the one Cluster API writes.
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
		// Made again after the pause, whose new observedGeneration would
		// otherwise be a condition to write on the pass that releases the
		// finalizer.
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

	current, err := r.currentControlPlane(ctx, lcp, cluster.Name)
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
	copied, copyErr := r.copySecrets(ctx, cluster, lcp, cp)
	if err := report(lcp, cp, copied); err != nil {
		return errors.Join(err, applyErr, copyErr)
	}
	return errors.Join(reportWriteError(lcp, copyErr), reportWriteError(lcp, applyErr))
}

// annotate writes on a copy, through a patch locked on the resourceVersion that
// the pass read: a cache that lags behind could hide a UID another object's
// copy has just been given, and an unlocked patch would replace it with this
// object's own, which the next pass then trusts. lcp stays as read, so the
// deferred patch never sends the annotations again.
func (r *Reconciler) annotate(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, written map[string]string) error {
	annotated := lcp.DeepCopy()
	annotations.AddAnnotations(annotated, written)
	return r.Patch(ctx, annotated, client.MergeFromWithOptions(lcp, client.MergeFromWithOptimisticLock{}))
}

// currentControlPlane returns nil when the ControlPlane does not exist.
func (r *Reconciler) currentControlPlane(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, name string) (*unstructured.Unstructured, error) {
	current := &unstructured.Unstructured{}
	current.SetGroupVersionKind(lodiav1alpha1.GroupVersion.WithKind("ControlPlane"))
	switch err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: lcp.Namespace, Name: name}, current); {
	case apierrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, err
	case !metav1.IsControlledBy(current, lcp):
		return nil, &controlledElsewhereError{kind: "ControlPlane", object: current}
	}
	return current, nil
}

// initialized reads past the cache: a stale LodiaControlPlane would recreate
// a ControlPlane it has already reported.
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
	cp.SetGroupVersionKind(lodiav1alpha1.GroupVersion.WithKind("ControlPlane"))
	cp.SetNamespace(cluster.Namespace)
	cp.SetName(cluster.Name)
	if current != nil {
		// A ControlPlane gone since the read fails the apply instead of being
		// created anew.
		cp.SetUID(current.GetUID())
	}
	cp.SetLabels(map[string]string{clusterv1.ClusterNameLabel: cluster.Name})
	cp.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(lcp, v1alpha1.GroupVersion.WithKind("LodiaControlPlane"))})
	if err := r.Apply(ctx, client.ApplyConfigurationFromUnstructured(cp), client.FieldOwner(FieldManager), client.ForceOwnership); err != nil {
		return nil, err
	}
	return cp, nil
}

func cidrs(blocks []string) []lodiav1alpha1.CIDR {
	out := make([]lodiav1alpha1.CIDR, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, lodiav1alpha1.CIDR(b))
	}
	return out
}

// copySecrets copies the CA bundle's certificates alone: the CA's key never
// leaves Lodia's PKI. Only the Secrets of this ControlPlane are copied: a
// predecessor's may still await the garbage collector. A source without its key
// counts as missing: applying it would blank the last good copy. One Secret's
// failure does not stop the other's copy. It returns whether both sources
// existed and were applied.
func (r *Reconciler) copySecrets(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, cp *unstructured.Unstructured) (bool, error) {
	copies := []struct {
		from    lodiav1alpha1.Secret
		fromKey string
		to      secret.Purpose
		toKey   string
	}{
		{lodiav1alpha1.AdminKubeconfigSecret, lodiav1alpha1.KubeconfigKey, secret.Kubeconfig, secret.KubeconfigDataName},
		{lodiav1alpha1.CABundleSecret, lodiav1alpha1.CACertKey, secret.ClusterCA, secret.TLSCrtDataName},
	}
	applied := 0
	var errs []error
	for _, c := range copies {
		source := &corev1.Secret{}
		if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: cluster.Namespace, Name: c.from.Name(cluster.Name)}, source); apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			errs = append(errs, err)
			continue
		}
		if !metav1.IsControlledBy(source, cp) || len(source.Data[c.fromKey]) == 0 {
			continue
		}
		if err := r.applySecret(ctx, cluster, lcp, secret.Name(cluster.Name, c.to), map[string][]byte{c.toKey: source.Data[c.fromKey]}); err != nil {
			errs = append(errs, err)
			continue
		}
		applied++
	}
	return applied == len(copies), errors.Join(errs...)
}

func (r *Reconciler) applySecret(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, name string, data map[string][]byte) error {
	current := &corev1.Secret{}
	if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: cluster.Namespace, Name: name}, current); err == nil {
		if !metav1.IsControlledBy(current, lcp) {
			return &controlledElsewhereError{kind: "Secret", object: current}
		}
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	owner := metav1.NewControllerRef(lcp, v1alpha1.GroupVersion.WithKind("LodiaControlPlane"))
	return r.Apply(ctx, corev1ac.Secret(name, cluster.Namespace).
		WithLabels(map[string]string{clusterv1.ClusterNameLabel: cluster.Name}).
		WithOwnerReferences(metav1ac.OwnerReference().
			WithAPIVersion(owner.APIVersion).WithKind(owner.Kind).WithName(owner.Name).WithUID(owner.UID).
			WithController(true).WithBlockOwnerDeletion(true)).
		WithType(clusterv1.ClusterSecretType).
		WithData(data),
		client.FieldOwner(FieldManager), client.ForceOwnership)
}

// ownerFixes are the reasons of Lodia's Progressing for what the owner has to
// fix, as Lodia's docs/api/controlplane.md lists them.
var ownerFixes = []string{lodiav1alpha1.ReasonUnsupported, lodiav1alpha1.ReasonFailed, lodiav1alpha1.ReasonMaintenanceFailed, lodiav1alpha1.ReasonTimeZoneUnsupported}

// awaited starts the reason of an input Lodia awaits, False, as Lodia's
// api/v1alpha1/conditions.go names it: WaitingFor<X>.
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

// reportLost keeps the verdict of a ControlPlane deleted behind the provider's
// back; docs/decisions/objects-of-another-controller-are-left-alone.md says why
// it is not recreated.
func reportLost(lcp *v1alpha1.LodiaControlPlane, name string) {
	setDown(lcp, v1alpha1.ControlPlaneNotFoundReason, fmt.Sprintf("ControlPlane %s is gone and is not recreated: delete the Cluster to start over", name))
}

func setDown(lcp *v1alpha1.LodiaControlPlane, reason, message string) {
	for _, conditionType := range []string{clusterv1.ReadyCondition, clusterv1.AvailableCondition} {
		conditions.Set(lcp, metav1.Condition{Type: conditionType, Status: metav1.ConditionFalse, Reason: reason, Message: message})
	}
}

// reportWriteError sets Ready for a write the API server refuses or another
// controller's object blocks; the pass is retried with backoff.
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
	kind   string
	object client.Object
}

func (e *controlledElsewhereError) Error() string {
	if owner := metav1.GetControllerOf(e.object); owner != nil {
		return fmt.Sprintf("%s %s is controlled by %s %s (uid %s)", e.kind, e.object.GetName(), owner.Kind, owner.Name, owner.UID)
	}
	return fmt.Sprintf("%s %s exists without a controller", e.kind, e.object.GetName())
}

// reconcileDelete keeps the finalizer until the ControlPlane is gone, which
// Lodia's own finalizer decides. Lodia admits the delete only once confirmed,
// and the provider confirms it only while the Cluster is being deleted; a
// refusal waits, as the other waits do, for an event of the Cluster or of the
// ControlPlane. Deleting says what the pass waits for.
func (r *Reconciler) reconcileDelete(ctx context.Context, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane) error {
	cp, err := r.currentControlPlane(ctx, lcp, cluster.Name)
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
		if !cluster.DeletionTimestamp.IsZero() {
			if err := r.confirm(ctx, cp); err != nil {
				return reportDeletionError(lcp, err)
			}
		}
		switch err := r.Delete(ctx, cp, client.Preconditions{UID: &uid}); {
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

// reconcileDeleteWithoutCluster releases the finalizer once the Cluster is
// gone: the garbage collector then deletes the ControlPlane and the copies,
// which this object owns. Lodia admits its delete of the ControlPlane only once
// confirmed, and a confirmation written after the collector's refusal does not
// wake it. Without the owner reference the pass waits for the one Cluster API
// writes, and confirms nothing.
func (r *Reconciler) reconcileDeleteWithoutCluster(ctx context.Context, lcp *v1alpha1.LodiaControlPlane, clusterIsGone bool) (reterr error) {
	// Without the owner reference the Cluster may still exist, and its pause is
	// not read here.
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
		if err := r.confirmTheGoneClustersControlPlane(ctx, lcp); err != nil {
			return reportDeletionError(lcp, err)
		}
	}
	completeDeletion(lcp)
	return nil
}

// completeDeletion writes conditions only to an object that another finalizer
// keeps: the patch helper sends them before the finalizer's removal, and the
// event of that write starts a pass that fails on an object already gone.
func completeDeletion(lcp *v1alpha1.LodiaControlPlane) {
	controllerutil.RemoveFinalizer(lcp, v1alpha1.Finalizer)
	if len(lcp.Finalizers) > 0 {
		setDeleting(lcp, clusterv1.DeletionCompletedReason, "Deletion completed")
	}
}

// waitingFor is Lodia's Ready of a ControlPlane that is being deleted, once
// it says Deleting, which only a deletion writes, at whatever generation: a
// spec edit during a deletion must not make the message flap. Any other Ready
// was written before the deletion.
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

// reportDeletionError names a refusal of the API server, which the owner can
// fix, and keeps any other error's text in the log, as KubeadmControlPlane
// does.
func reportDeletionError(lcp *v1alpha1.LodiaControlPlane, err error) error {
	if apierrors.IsForbidden(err) || apierrors.IsInvalid(err) {
		setDeleting(lcp, v1alpha1.RefusedReason, err.Error())
	} else {
		setDeleting(lcp, clusterv1.InternalErrorReason, "Please check controller logs for errors")
	}
	return err
}

func (r *Reconciler) confirmTheGoneClustersControlPlane(ctx context.Context, lcp *v1alpha1.LodiaControlPlane) error {
	cp, err := r.currentControlPlane(ctx, lcp, ownerClusterName(lcp))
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

// ownerClusterName is the name that util.GetOwnerCluster looks the Cluster up
// by.
func ownerClusterName(lcp *v1alpha1.LodiaControlPlane) string {
	for _, ref := range lcp.OwnerReferences {
		if gv, err := schema.ParseGroupVersion(ref.APIVersion); err == nil && ref.Kind == "Cluster" && gv.Group == clusterv1.GroupVersion.Group {
			return ref.Name
		}
	}
	return ""
}

// confirm writes Lodia's lodia.io/deletion-confirmed on the ControlPlane in a
// patch that carries the UID the pass read, which a ControlPlane created since
// under the same name refuses as a change of its UID.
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
