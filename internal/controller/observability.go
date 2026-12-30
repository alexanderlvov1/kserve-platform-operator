package controller

import (
	"context"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
)

const (
	serviceMonitorName = "kserve-platform-controller-metrics"
	dashboardName      = "kserve-platform-dashboard"
	// dashboardLabel is the label the Grafana dashboard sidecar selects on.
	dashboardLabel = "grafana_dashboard"
	dashboardKey   = "kserve-controller.json"
)

var serviceMonitorGVK = schema.GroupVersionKind{Group: "monitoring.coreos.com", Version: "v1", Kind: "ServiceMonitor"}

// reconcileObservability applies, or removes, the two objects behind spec.observability.enabled in
// the KServe release namespace: a ServiceMonitor for the KServe controller metrics and a Grafana
// dashboard ConfigMap. Only objects carrying the managed label are ever deleted. It runs once the
// releases are ready, because the namespace and the metrics Service come from kserve-resources.
func (r *KServePlatformReconciler) reconcileObservability(ctx context.Context, s *state) error {
	if !s.cr.Spec.Observability.Enabled {
		if err := r.deleteManaged(ctx, serviceMonitorGVK, serviceMonitorName); err != nil {
			return err
		}
		return r.deleteManaged(ctx, corev1.SchemeGroupVersion.WithKind("ConfigMap"), dashboardName)
	}
	for _, p := range s.cr.Status.Prerequisites {
		if p.Name == prereqPrometheus && !p.Satisfied {
			return nil // setObservability already reported it
		}
	}

	dashboard, err := dashboardJSON(r.KServeNamespace)
	if err != nil {
		return err
	}
	cm := &corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{
			Name: dashboardName, Namespace: r.KServeNamespace,
			Labels: map[string]string{ManagedLabel: valueTrue, dashboardLabel: "1"},
		},
		Data: map[string]string{dashboardKey: dashboard},
	}
	if err := r.Patch(ctx, r.serviceMonitor(), client.Apply, client.FieldOwner(FieldManager), client.ForceOwnership); err != nil { //nolint:staticcheck // SA1019: server-side apply of typed objects has no non-deprecated equivalent without generated apply configurations
		return fmt.Errorf("apply ServiceMonitor %s/%s: %w", r.KServeNamespace, serviceMonitorName, err)
	}
	if err := r.Patch(ctx, cm, client.Apply, client.FieldOwner(FieldManager), client.ForceOwnership); err != nil { //nolint:staticcheck // SA1019: server-side apply of typed objects has no non-deprecated equivalent without generated apply configurations
		return fmt.Errorf("apply ConfigMap %s/%s: %w", r.KServeNamespace, dashboardName, err)
	}
	s.set(platformv1alpha1.ConditionObservabilityReady, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled,
		"ServiceMonitor and Grafana dashboard ConfigMap are applied")
	return nil
}

// serviceMonitor targets kserve-controller-manager-metrics-service of the kserve-resources chart:
// the Service whose port is named https (8443, served by kube-rbac-proxy over a self-signed
// certificate). The chart's other controller Service has an unnamed port, so it never matches.
func (r *KServePlatformReconciler) serviceMonitor() *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"namespaceSelector": map[string]any{"matchNames": []any{r.KServeNamespace}},
			"selector": map[string]any{"matchLabels": map[string]any{
				"control-plane":               "kserve-controller-manager",
				"app.kubernetes.io/component": "kserve",
			}},
			"endpoints": []any{map[string]any{
				"port":            "https",
				"scheme":          "https",
				"interval":        "30s",
				"bearerTokenFile": "/var/run/secrets/kubernetes.io/serviceaccount/token",
				"tlsConfig":       map[string]any{"insecureSkipVerify": true},
			}},
		},
	}}
	u.SetGroupVersionKind(serviceMonitorGVK)
	u.SetName(serviceMonitorName)
	u.SetNamespace(r.KServeNamespace)
	u.SetLabels(map[string]string{ManagedLabel: valueTrue})
	return u
}

// deleteManaged deletes the named object in the KServe namespace if it exists and carries the
// managed label. A missing kind (CRD not installed) or object is not an error.
func (r *KServePlatformReconciler) deleteManaged(ctx context.Context, gvk schema.GroupVersionKind, name string) error {
	obj := &metav1.PartialObjectMetadata{}
	obj.SetGroupVersionKind(gvk)
	err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.KServeNamespace, Name: name}, obj)
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get %s %s/%s: %w", gvk.Kind, r.KServeNamespace, name, err)
	}
	if obj.Labels[ManagedLabel] != valueTrue {
		return nil
	}
	if err := r.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete %s %s/%s: %w", gvk.Kind, r.KServeNamespace, name, err)
	}
	return nil
}

// dashboardJSON is a small Grafana dashboard over the controller-runtime metrics the KServe
// controller exports.
func dashboardJSON(namespace string) (string, error) {
	panel := func(id int, title, expr string, x int) map[string]any {
		return map[string]any{
			"id": id, "type": "timeseries", "title": title,
			"gridPos": map[string]any{"h": 8, "w": 12, "x": x, "y": 0},
			"targets": []any{map[string]any{"refId": "A", "expr": expr}},
		}
	}
	d := map[string]any{
		"title": "KServe controller", "uid": "kserve-platform-controller", "schemaVersion": 39,
		"version": 1, "editable": false, "refresh": "30s", "time": map[string]any{"from": "now-1h", "to": "now"},
		"tags": []any{"kserve"},
		"panels": []any{
			panel(1, "Reconciles per second",
				fmt.Sprintf(`sum by (controller, result) (rate(controller_runtime_reconcile_total{namespace=%q}[5m]))`, namespace), 0),
			panel(2, "Work queue depth",
				fmt.Sprintf(`sum by (name) (workqueue_depth{namespace=%q})`, namespace), 12),
		},
	}
	b, err := json.Marshal(d)
	if err != nil {
		return "", fmt.Errorf("marshal dashboard: %w", err)
	}
	return string(b), nil
}
