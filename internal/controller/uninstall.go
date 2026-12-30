package controller

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
)

const (
	// Finalizer runs the uninstall flow before the KServePlatform disappears.
	Finalizer = "platform.kserveplatform.io/uninstall"
	// AllowOrphanISVCsAnnotation lets deletion proceed while InferenceServices exist.
	AllowOrphanISVCsAnnotation = "platform.kserveplatform.io/allow-orphan-isvcs"
	// DeleteCRDsAnnotation makes deletion also remove the KServe CRDs, and with them every
	// InferenceService. It only takes effect when its value equals the object's metadata.uid, so
	// it cannot be set by accident or copied from another cluster.
	DeleteCRDsAnnotation = "platform.kserveplatform.io/delete-crds"

	servingGroup = "serving.kserve.io"
)

var inferenceServiceListGVK = schema.GroupVersionKind{Group: servingGroup, Version: "v1beta1", Kind: "InferenceServiceList"}

// reconcileDelete runs the uninstall flow. Namespaces are never deleted.
//
//   - InferenceServices exist and allow-orphan-isvcs is not "true": UninstallBlocked, finalizer kept.
//   - Otherwise Uninstall(kserve-runtime-configs) -> Uninstall(kserve-resources). The CRDs stay,
//     protected by the keep annotation.
//   - With delete-crds equal to metadata.uid: Upgrade(kserve-crd, StripKeep) -> Uninstall(kserve-runtime-configs) ->
//     Uninstall(kserve-resources) -> Uninstall(kserve-crd), then an explicit delete of any serving.kserve.io CRD still present.
func (r *KServePlatformReconciler) reconcileDelete(ctx context.Context, cr *platformv1alpha1.KServePlatform) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	if !controllerutil.ContainsFinalizer(cr, Finalizer) {
		return ctrl.Result{}, nil
	}
	s := newState(cr, r.now)

	if cr.Annotations[AllowOrphanISVCsAnnotation] != valueTrue {
		namespaces, count, err := r.inferenceServiceNamespaces(ctx)
		if err != nil {
			return ctrl.Result{}, err
		}
		if count > 0 {
			msg := fmt.Sprintf("Uninstall blocked by %d InferenceService(s) in namespaces: %s; delete them or set annotation %s=true",
				count, strings.Join(namespaces, ", "), AllowOrphanISVCsAnnotation)
			r.Recorder.Eventf(cr, corev1.EventTypeWarning, platformv1alpha1.ReasonUninstallBlocked, "%s", msg)
			s.ready(false, platformv1alpha1.ReasonUninstallBlocked, msg)
			s.degraded(true, platformv1alpha1.ReasonUninstallBlocked, msg)
			s.progressing(false, "", "")
			return r.finish(ctx, s, ctrl.Result{RequeueAfter: pollInterval * 2}, nil)
		}
	}

	deleteCRDs := deleteCRDsConfirmed(cr)
	if v, ok := cr.Annotations[DeleteCRDsAnnotation]; ok && !deleteCRDs {
		r.Recorder.Eventf(cr, corev1.EventTypeWarning, "DeleteCRDsIgnored",
			"Annotation %s ignored: its value must equal metadata.uid (%s), got %q; the KServe CRDs are kept", DeleteCRDsAnnotation, cr.UID, v)
	}
	if err := r.uninstall(ctx, deleteCRDs); err != nil {
		log.Error(err, "Uninstall failed")
		msg := err.Error()
		r.Recorder.Eventf(cr, corev1.EventTypeWarning, platformv1alpha1.ReasonUninstallFailed, "%s", msg)
		s.ready(false, platformv1alpha1.ReasonUninstallFailed, msg)
		s.degraded(true, platformv1alpha1.ReasonUninstallFailed, msg)
		s.progressing(false, "", "")
		return r.finish(ctx, s, ctrl.Result{RequeueAfter: backoffBase}, nil)
	}

	base := cr.DeepCopy()
	controllerutil.RemoveFinalizer(cr, Finalizer)
	if err := r.Patch(ctx, cr, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	log.Info("Uninstalled KServe releases", "deleteCRDs", deleteCRDs)
	return ctrl.Result{}, nil
}

// deleteCRDsConfirmed is true only when the delete-crds annotation carries the object's own UID.
func deleteCRDsConfirmed(cr *platformv1alpha1.KServePlatform) bool {
	return cr.UID != "" && cr.Annotations[DeleteCRDsAnnotation] == string(cr.UID)
}

func (r *KServePlatformReconciler) uninstall(ctx context.Context, deleteCRDs bool) error {
	if deleteCRDs {
		crdSt, err := r.releaseState(ctx, helm.ChartCRD)
		if err != nil {
			return err
		}
		if crdSt != nil && crdSt.Deployed != nil {
			// The only render without the keep annotation. It keeps the release at its installed version.
			req := helm.Request{Name: helm.ChartCRD, Version: crdSt.Deployed.AppVersion, StripKeep: true}
			if err := r.Helm.Upgrade(ctx, req); err != nil {
				return fmt.Errorf("strip keep annotation from %s: %w", helm.ChartCRD, err)
			}
		}
	}
	// The runtime configs go first: their ClusterServingRuntimes depend on the KServe CRDs and webhook.
	if err := r.Helm.Uninstall(ctx, helm.ChartRuntimeConfigs); err != nil {
		return fmt.Errorf("uninstall %s: %w", helm.ChartRuntimeConfigs, err)
	}
	if err := r.Helm.Uninstall(ctx, helm.ChartResources); err != nil {
		return fmt.Errorf("uninstall %s: %w", helm.ChartResources, err)
	}
	if !deleteCRDs {
		return nil
	}
	if err := r.Helm.Uninstall(ctx, helm.ChartCRD); err != nil {
		return fmt.Errorf("uninstall %s: %w", helm.ChartCRD, err)
	}
	return r.deleteServingCRDs(ctx)
}

// deleteServingCRDs removes any serving.kserve.io CRD that Helm left behind.
func (r *KServePlatformReconciler) deleteServingCRDs(ctx context.Context) error {
	list := &metav1.PartialObjectMetadataList{}
	list.SetGroupVersionKind(crdGVK.GroupVersion().WithKind("CustomResourceDefinitionList"))
	if err := r.Reader.List(ctx, list); err != nil {
		return fmt.Errorf("list CRDs: %w", err)
	}
	for i := range list.Items {
		crd := &list.Items[i]
		if !strings.HasSuffix(crd.Name, "."+servingGroup) {
			continue
		}
		if err := r.Delete(ctx, crd); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete CRD %s: %w", crd.Name, err)
		}
	}
	return nil
}

// inferenceServiceNamespaces returns the sorted namespaces holding InferenceServices and the
// total count. A cluster without the CRD has none.
func (r *KServePlatformReconciler) inferenceServiceNamespaces(ctx context.Context) ([]string, int, error) {
	list := &metav1.PartialObjectMetadataList{}
	list.SetGroupVersionKind(inferenceServiceListGVK)
	if err := r.Reader.List(ctx, list); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("list InferenceServices: %w", err)
	}
	var namespaces []string
	for _, item := range list.Items {
		namespaces = append(namespaces, item.Namespace)
	}
	slices.Sort(namespaces)
	return slices.Compact(namespaces), len(list.Items), nil
}
