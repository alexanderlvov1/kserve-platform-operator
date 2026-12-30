package controller

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
)

// Prerequisite names reported in status.prerequisites.
const (
	prereqCertManagerCRD     = "cert-manager-crd"
	prereqCertManagerWebhook = "cert-manager-webhook"
	prereqKnativeServing     = "knative-serving"
	prereqKnativeNetworking  = "knative-networking"
	prereqGatewayAPI         = "gateway-api"
	prereqPrometheus         = "prometheus-operator"
	prereqGPU                = "GPUCapacityAdvertised"

	kourierNamespace = "kourier-system"
)

// checkPrerequisites runs read-only discovery for everything KServe needs and the operator never
// installs. It uses an uncached reader so it adds no cluster-wide informers.
func (r *KServePlatformReconciler) checkPrerequisites(ctx context.Context, cr *platformv1alpha1.KServePlatform) ([]platformv1alpha1.PrerequisiteStatus, error) {
	var out []platformv1alpha1.PrerequisiteStatus
	add := func(name string, required, ok bool, msg string) {
		out = append(out, platformv1alpha1.PrerequisiteStatus{Name: name, Required: required, Satisfied: ok, Message: msg})
	}
	crd := func(name, crdName string) error {
		ok, err := r.crdExists(ctx, crdName)
		if err != nil {
			return err
		}
		msg := "CRD " + crdName + " found"
		if !ok {
			msg = "CRD " + crdName + " not found"
		}
		add(name, true, ok, msg)
		return nil
	}

	if err := crd(prereqCertManagerCRD, "certificates.cert-manager.io"); err != nil {
		return nil, err
	}
	avail, msg, err := r.deploymentAvailable(ctx, r.CertManagerNamespace, "cert-manager-webhook")
	if err != nil {
		return nil, err
	}
	add(prereqCertManagerWebhook, true, avail, msg)

	if cr.Spec.DeploymentMode == platformv1alpha1.DeploymentModeServerless {
		if err := crd(prereqKnativeServing, "services.serving.knative.dev"); err != nil {
			return nil, err
		}
		istio, err := r.crdExists(ctx, "gateways.networking.istio.io")
		if err != nil {
			return nil, err
		}
		kourier, kmsg, err := r.deploymentAvailable(ctx, kourierNamespace, "3scale-kourier-gateway")
		if err != nil {
			return nil, err
		}
		nmsg := "Neither the Istio gateways CRD nor the Kourier gateway Deployment was found"
		if istio {
			nmsg = "Istio gateways CRD found"
		} else if kourier {
			nmsg = kmsg
		}
		add(prereqKnativeNetworking, true, istio || kourier, nmsg)
	}
	if cr.Spec.Profile == platformv1alpha1.ProfileEnterprise {
		if err := crd(prereqGatewayAPI, "gateways.gateway.networking.k8s.io"); err != nil {
			return nil, err
		}
	}
	if cr.Spec.Observability.Enabled {
		if err := crd(prereqPrometheus, "servicemonitors.monitoring.coreos.com"); err != nil {
			return nil, err
		}
	}
	if cr.Spec.GPU.Enabled {
		ok, msg, err := r.gpuAdvertised(ctx, cr.Spec.GPU.ResourceName)
		if err != nil {
			return nil, err
		}
		add(prereqGPU, false, ok, msg)
	}
	return out, nil
}

func missingPrerequisites(ps []platformv1alpha1.PrerequisiteStatus) []string {
	var names []string
	for _, p := range ps {
		if p.Required && !p.Satisfied {
			names = append(names, p.Name)
		}
	}
	return names
}

func (r *KServePlatformReconciler) crdExists(ctx context.Context, name string) (bool, error) {
	crd := &metav1.PartialObjectMetadata{}
	crd.SetGroupVersionKind(crdGVK)
	err := r.Reader.Get(ctx, types.NamespacedName{Name: name}, crd)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get CRD %s: %w", name, err)
	}
	return true, nil
}

func (r *KServePlatformReconciler) deploymentAvailable(ctx context.Context, namespace, name string) (bool, string, error) {
	d := &appsv1.Deployment{}
	err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, d)
	if apierrors.IsNotFound(err) {
		return false, fmt.Sprintf("Deployment %s/%s not found", namespace, name), nil
	}
	if err != nil {
		return false, "", fmt.Errorf("get Deployment %s/%s: %w", namespace, name, err)
	}
	if !deploymentIsAvailable(d) {
		return false, fmt.Sprintf("Deployment %s/%s is not Available", namespace, name), nil
	}
	return true, fmt.Sprintf("Deployment %s/%s is Available", namespace, name), nil
}

func deploymentIsAvailable(d *appsv1.Deployment) bool {
	for _, c := range d.Status.Conditions {
		if c.Type == appsv1.DeploymentAvailable {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// gpuAdvertised is informational: it never verifies CUDA or drivers.
func (r *KServePlatformReconciler) gpuAdvertised(ctx context.Context, resourceName string) (bool, string, error) {
	if resourceName == "" {
		resourceName = "nvidia.com/gpu"
	}
	nodes := &corev1.NodeList{}
	if err := r.Reader.List(ctx, nodes); err != nil {
		return false, "", fmt.Errorf("list nodes: %w", err)
	}
	for _, n := range nodes.Items {
		if q, ok := n.Status.Capacity[corev1.ResourceName(resourceName)]; ok && !q.IsZero() {
			return true, fmt.Sprintf("Node %s advertises %s; this does not verify drivers or CUDA", n.Name, resourceName), nil
		}
	}
	return false, fmt.Sprintf("No node advertises %s; this check does not verify drivers or CUDA", resourceName), nil
}
