package controller

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	ctrl "sigs.k8s.io/controller-runtime"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/yaml"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
)

// repairDrift probes every object of the deployed release manifests with metadata-only GETs. An
// object that is missing, or has lost the managed label, triggers an Upgrade of that release with
// the same version and values (the ADR 0001 finding is that an unchanged-values Upgrade
// recreates deleted objects). Drift means missing objects or labels only, not field edits.
//
// It returns done=true when the reconcile must stop here (a repair failed). A failed repair sets
// Degraded=DriftRepairFailed and is retried after backoffBase; it never rolls back, because
// nothing changed version-wise. A successful repair falls through to the readiness check.
func (r *KServePlatformReconciler) repairDrift(ctx context.Context, s *state, crdSt, resSt, rtSt *helm.ReleaseState, values map[string]any) (ctrl.Result, bool, error) {
	cr := s.cr
	version := string(cr.Spec.Version)
	log := logf.FromContext(ctx)

	// A failed repair is retried once backoffBase has passed since it, not on every event.
	if c := s.condition(platformv1alpha1.ConditionDegraded); c != nil && c.Status == metav1.ConditionTrue && c.Reason == platformv1alpha1.ReasonDriftRepairFailed {
		if remaining := c.LastTransitionTime.Add(backoffBase).Sub(r.now()); remaining > 0 {
			return ctrl.Result{RequeueAfter: remaining}, true, nil
		}
	}

	var repaired []string
	for _, rel := range []struct {
		name   string
		st     *helm.ReleaseState
		values map[string]any
	}{{helm.ChartCRD, crdSt, nil}, {helm.ChartResources, resSt, values}, {helm.ChartRuntimeConfigs, rtSt, helm.RuntimeConfigsValues()}} {
		if rel.st == nil || rel.st.Deployed == nil {
			continue
		}
		missing, err := r.missingObjects(ctx, rel.st.Deployed.Manifest)
		if err != nil {
			return ctrl.Result{}, false, err
		}
		if len(missing) == 0 {
			continue
		}
		if err := r.Helm.Upgrade(ctx, helm.Request{Name: rel.name, Version: version, Values: rel.values}); err != nil {
			msg := fmt.Sprintf("Repair of %s failed: %v; missing: %s", rel.name, err, strings.Join(missing, ", "))
			log.Error(err, "Drift repair failed", "release", rel.name)
			r.Recorder.Eventf(cr, corev1.EventTypeWarning, platformv1alpha1.ReasonDriftRepairFailed, "%s", msg)
			s.ready(false, platformv1alpha1.ReasonDriftRepairFailed, msg)
			s.progressing(false, "", "")
			s.degraded(true, platformv1alpha1.ReasonDriftRepairFailed, msg)
			s.restamp(platformv1alpha1.ConditionDegraded)
			return ctrl.Result{RequeueAfter: backoffBase}, true, nil
		}
		log.Info("Repaired drift", "release", rel.name, "objects", missing)
		repaired = append(repaired, missing...)
	}
	if len(repaired) == 0 {
		return ctrl.Result{}, false, nil
	}
	cr.Status.LastDriftRepair = &platformv1alpha1.DriftRepair{Time: metav1.NewTime(r.now()), Objects: repaired}
	r.Recorder.Eventf(cr, corev1.EventTypeNormal, "DriftRepaired", "Repaired %d object(s): %s", len(repaired), strings.Join(repaired, ", "))
	s.degraded(false, "", "")
	return ctrl.Result{}, false, nil
}

// missingObjects returns "Kind namespace/name" for each manifest object that does not exist or
// does not carry the managed label.
func (r *KServePlatformReconciler) missingObjects(ctx context.Context, manifest string) ([]string, error) {
	var missing []string
	reader := utilyaml.NewYAMLReader(bufio.NewReader(strings.NewReader(manifest)))
	for {
		doc, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return missing, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read release manifest: %w", err)
		}
		obj := map[string]any{}
		if err := yaml.Unmarshal(doc, &obj); err != nil {
			return nil, fmt.Errorf("parse release manifest: %w", err)
		}
		if len(obj) == 0 {
			continue
		}
		u := &unstructured.Unstructured{Object: obj}
		gvk := u.GroupVersionKind()
		namespace := u.GetNamespace()
		mapping, err := r.Client.RESTMapper().RESTMapping(gvk.GroupKind(), gvk.Version)
		switch {
		case meta.IsNoMatchError(err):
			missing = append(missing, describe(gvk.Kind, namespace, u.GetName()))
			continue
		case err != nil:
			return nil, fmt.Errorf("map %s: %w", gvk, err)
		case mapping.Scope.Name() == meta.RESTScopeNameNamespace && namespace == "":
			namespace = r.KServeNamespace
		case mapping.Scope.Name() == meta.RESTScopeNameRoot:
			namespace = ""
		}
		got := &metav1.PartialObjectMetadata{}
		got.SetGroupVersionKind(gvk)
		err = r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: u.GetName()}, got)
		switch {
		case apierrors.IsNotFound(err) || meta.IsNoMatchError(err):
			missing = append(missing, describe(gvk.Kind, namespace, u.GetName()))
		case err != nil:
			return nil, fmt.Errorf("get %s %s/%s: %w", gvk.Kind, namespace, u.GetName(), err)
		case got.Labels[ManagedLabel] != valueTrue:
			missing = append(missing, describe(gvk.Kind, namespace, u.GetName()))
		}
	}
}

func describe(kind, namespace, name string) string {
	if namespace == "" {
		return kind + " " + name
	}
	return kind + " " + namespace + "/" + name
}
