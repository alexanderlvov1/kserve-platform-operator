/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
)

// SingletonName is the only accepted KServePlatform name, also enforced by the CRD.
const SingletonName = "default"

// DefaultReadinessTimeout bounds how long a release may take to become ready, or sit in a
// pending-* Helm state, before the reconciler treats it as failed.
const DefaultReadinessTimeout = 10 * time.Minute

var crdGVK = schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"}

// KServePlatformReconciler reconciles a KServePlatform object
type KServePlatformReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Reader is an uncached reader for prerequisite and readiness checks.
	Reader   client.Reader
	Recorder record.EventRecorder
	Helm     helm.Client

	// KServeNamespace is where the KServe charts are installed.
	KServeNamespace string
	// OperatorNamespace is the operator's own namespace. It cannot be bootstrapped as a team namespace.
	OperatorNamespace string
	// CertManagerNamespace is where cert-manager runs; empty means cert-manager.
	CertManagerNamespace string
	// ReadinessTimeout defaults to DefaultReadinessTimeout.
	ReadinessTimeout time.Duration

	// Versions defaults to helm.SupportedVersions. Tests inject a longer list.
	Versions []string
	// Values defaults to helm.ResourcesValues. Tests inject a wrapper for test-only versions.
	Values func(helm.ValuesInput) (map[string]any, error)
	// Now defaults to time.Now. Tests inject a controllable clock.
	Now func() time.Time
}

// +kubebuilder:rbac:groups=platform.kserveplatform.io,resources=kserveplatforms,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=platform.kserveplatform.io,resources=kserveplatforms/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=platform.kserveplatform.io,resources=kserveplatforms/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// +kubebuilder:rbac:groups="",resources=nodes,verbs=get;list
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=resourcequotas;limitranges,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=rolebindings,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=clusterroles,verbs=bind,resourceNames=kserve-platform-team-edit
// +kubebuilder:rbac:groups=serving.kserve.io,resources=inferenceservices,verbs=get;list;watch
// +kubebuilder:rbac:groups=monitoring.coreos.com,resources=servicemonitors,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch;create;update;patch;delete

func (r *KServePlatformReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *KServePlatformReconciler) versions() []string {
	if r.Versions != nil {
		return r.Versions
	}
	return helm.SupportedVersions
}

func (r *KServePlatformReconciler) values() func(helm.ValuesInput) (map[string]any, error) {
	if r.Values != nil {
		return r.Values
	}
	return helm.ResourcesValues
}

func (r *KServePlatformReconciler) readinessTimeout() time.Duration {
	if r.ReadinessTimeout > 0 {
		return r.ReadinessTimeout
	}
	return DefaultReadinessTimeout
}

// Reconcile drives the singleton KServePlatform: prerequisites, kserve-crd (forward-only),
// kserve-resources, readiness, then one status patch.
func (r *KServePlatformReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	cr := &platformv1alpha1.KServePlatform{}
	if err := r.Get(ctx, req.NamespacedName, cr); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if cr.Name != SingletonName {
		log.Info("Ignored KServePlatform that is not the singleton", "name", cr.Name)
		return ctrl.Result{}, nil
	}

	if !cr.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, cr)
	}
	if !controllerutil.ContainsFinalizer(cr, Finalizer) {
		base := cr.DeepCopy()
		controllerutil.AddFinalizer(cr, Finalizer)
		if err := r.Patch(ctx, cr, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, err
		}
	}

	s := newState(cr, r.now)

	prereqs, err := r.checkPrerequisites(ctx, cr)
	if err != nil {
		return r.finish(ctx, s, ctrl.Result{}, err)
	}
	cr.Status.Prerequisites = prereqs
	r.setObservability(s, prereqs)

	if missing := missingPrerequisites(prereqs); len(missing) > 0 {
		// No Helm call of any kind and no prerequisite is installed.
		msg := "Missing prerequisites: " + strings.Join(missing, ", ")
		s.set(platformv1alpha1.ConditionPrerequisitesSatisfied, metav1.ConditionFalse, platformv1alpha1.ReasonPrerequisitesMissing, msg)
		s.ready(false, platformv1alpha1.ReasonPrerequisitesMissing, msg)
		s.progressing(false, "", "")
		s.degraded(false, "", "")
		log.Info("Prerequisites missing", "missing", missing)
		return r.finish(ctx, s, ctrl.Result{RequeueAfter: 30 * time.Second}, nil)
	}
	s.set(platformv1alpha1.ConditionPrerequisitesSatisfied, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled, "All required prerequisites are satisfied")

	res, err := r.reconcileReleases(ctx, s)
	return r.finish(ctx, s, res, err)
}

// finish persists status even when the reconcile body returned an error.
func (r *KServePlatformReconciler) finish(ctx context.Context, s *state, res ctrl.Result, err error) (ctrl.Result, error) {
	if ferr := s.flush(ctx, r.Client); ferr != nil && err == nil {
		err = ferr
	}
	return res, err
}

func (r *KServePlatformReconciler) setObservability(s *state, prereqs []platformv1alpha1.PrerequisiteStatus) {
	if !s.cr.Spec.Observability.Enabled {
		s.set(platformv1alpha1.ConditionObservabilityReady, metav1.ConditionTrue, platformv1alpha1.ReasonDisabled, "Observability is disabled")
		return
	}
	for _, p := range prereqs {
		if p.Name == prereqPrometheus && !p.Satisfied {
			s.set(platformv1alpha1.ConditionObservabilityReady, metav1.ConditionFalse, platformv1alpha1.ReasonPrerequisitesMissing, p.Message)
			return
		}
	}
	s.set(platformv1alpha1.ConditionObservabilityReady, metav1.ConditionFalse, platformv1alpha1.ReasonNotReady,
		"Waiting for the KServe release to be ready before applying the ServiceMonitor and dashboard")
}

// labelPredicate passes an event when the object, before or after an update, matches. Matching
// the old object too means a lost label still triggers a reconcile.
func labelPredicate(match func(client.Object) bool) predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(e event.CreateEvent) bool { return match(e.Object) },
		DeleteFunc:  func(e event.DeleteEvent) bool { return match(e.Object) },
		UpdateFunc:  func(e event.UpdateEvent) bool { return match(e.ObjectOld) || match(e.ObjectNew) },
		GenericFunc: func(e event.GenericEvent) bool { return match(e.Object) },
	}
}

// SetupWithManager sets up the controller with the Manager.
func (r *KServePlatformReconciler) SetupWithManager(mgr ctrl.Manager) error {
	toSingleton := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: SingletonName}}}
	})
	bootstrapped := builder.WithPredicates(labelPredicate(func(o client.Object) bool {
		return o.GetLabels()[BootstrappedByLabel] == SingletonName
	}))
	releaseDeployments := builder.WithPredicates(labelPredicate(func(o client.Object) bool {
		return o.GetNamespace() == r.KServeNamespace && o.GetLabels()[ManagedLabel] == valueTrue
	}))
	return ctrl.NewControllerManagedBy(mgr).
		For(&platformv1alpha1.KServePlatform{}).
		Watches(&corev1.Namespace{}, toSingleton, bootstrapped).
		Watches(&corev1.ResourceQuota{}, toSingleton, bootstrapped).
		Watches(&corev1.LimitRange{}, toSingleton, bootstrapped).
		Watches(&networkingv1.NetworkPolicy{}, toSingleton, bootstrapped).
		Watches(&rbacv1.RoleBinding{}, toSingleton, bootstrapped).
		Watches(&appsv1.Deployment{}, toSingleton, releaseDeployments).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Named("kserveplatform").
		Complete(r)
}
