package controller

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
)

const (
	// FieldManager owns everything the operator server-side applies.
	FieldManager = "kserve-platform-operator"
	// BootstrappedByLabel marks a namespace, and the objects in it, as created from spec.namespaces.
	BootstrappedByLabel = "platform.kserveplatform.io/bootstrapped-by"

	quotaName       = "kserve-platform-quota"
	limitRangeName  = "kserve-platform-defaults"
	networkPolicy   = "kserve-platform-default"
	teamEditRole    = "kserve-platform-team-edit"
	defaultGPUQuota = "nvidia.com/gpu"
)

// reconcileNamespaces server-side applies the bootstrap objects of every spec.namespaces entry and
// records namespaces that were bootstrapped but are no longer in the spec. It never deletes
// anything: a removed entry leaves its Namespace, quota, limits, policy, binding and workloads in
// place and only shows up in status.orphanedNamespaces.
//
// Entries that are reserved (the operator and KServe namespaces, kube-*, default) or that name an
// existing Namespace this operator did not create are not applied and are returned as rejections.
// Adoption is create-only: a Namespace without the bootstrapped-by label is never labelled.
func (r *KServePlatformReconciler) reconcileNamespaces(ctx context.Context, s *state) ([]string, error) {
	cr := s.cr
	wanted := map[string]bool{}
	var rejected []string
	for _, ns := range cr.Spec.Namespaces {
		wanted[ns.Name] = true
		reject, err := r.namespaceRejection(ctx, ns.Name)
		if err != nil {
			return nil, err
		}
		if reject != "" {
			rejected = append(rejected, ns.Name+": "+reject)
			continue
		}
		for _, obj := range r.bootstrapObjects(cr, ns) {
			if err := r.Patch(ctx, obj, client.Apply, client.FieldOwner(FieldManager), client.ForceOwnership); err != nil { //nolint:staticcheck // SA1019: server-side apply of typed objects has no non-deprecated equivalent without generated apply configurations
				return nil, fmt.Errorf("apply %T %s/%s: %w", obj, obj.GetNamespace(), obj.GetName(), err)
			}
		}
	}

	list := &corev1.NamespaceList{}
	if err := r.Reader.List(ctx, list, client.MatchingLabels{BootstrappedByLabel: SingletonName}); err != nil {
		return nil, fmt.Errorf("list bootstrapped namespaces: %w", err)
	}
	var orphans []string
	for _, ns := range list.Items {
		if !wanted[ns.Name] {
			orphans = append(orphans, ns.Name)
		}
	}
	slices.Sort(orphans)
	cr.Status.OrphanedNamespaces = orphans
	return rejected, nil
}

// namespaceRejection returns why a spec.namespaces entry must not be bootstrapped, or "".
func (r *KServePlatformReconciler) namespaceRejection(ctx context.Context, name string) (string, error) {
	switch {
	case name == r.KServeNamespace || (r.OperatorNamespace != "" && name == r.OperatorNamespace):
		return "reserved for the operator or KServe", nil
	case name == "default" || strings.HasPrefix(name, "kube-"):
		return "reserved namespace name", nil
	}
	existing := &corev1.Namespace{}
	err := r.Reader.Get(ctx, types.NamespacedName{Name: name}, existing)
	switch {
	case apierrors.IsNotFound(err):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("get Namespace %s: %w", name, err)
	case existing.Labels[BootstrappedByLabel] != SingletonName:
		return "already exists and was not bootstrapped by this operator, so it is not adopted", nil
	}
	return "", nil
}

// reportRejectedNamespaces sets Degraded for rejected spec.namespaces entries, or clears it. The
// Warning Event is emitted only when the message changes, so repeated reconciles stay quiet.
func (r *KServePlatformReconciler) reportRejectedNamespaces(s *state, rejected []string) {
	if len(rejected) == 0 {
		s.degraded(false, "", "")
		return
	}
	msg := "Namespaces not bootstrapped: " + strings.Join(rejected, "; ")
	if c := s.condition(platformv1alpha1.ConditionDegraded); c == nil || c.Reason != platformv1alpha1.ReasonNamespaceRejected || c.Message != msg {
		r.Recorder.Eventf(s.cr, corev1.EventTypeWarning, platformv1alpha1.ReasonNamespaceRejected, "%s", msg)
	}
	s.degraded(true, platformv1alpha1.ReasonNamespaceRejected, msg)
}

// bootstrapObjects builds the objects applied for one namespace entry. The Namespace carries
// labels only and no ownerReference, so deleting the KServePlatform never garbage-collects it.
func (r *KServePlatformReconciler) bootstrapObjects(cr *platformv1alpha1.KServePlatform, spec platformv1alpha1.NamespaceSpec) []client.Object {
	labels := map[string]string{BootstrappedByLabel: SingletonName}
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: spec.Name, Labels: labels}
	}

	ns := &corev1.Namespace{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"},
		ObjectMeta: metav1.ObjectMeta{Name: spec.Name, Labels: labels},
	}
	objs := []client.Object{ns}

	if hard := quotaHard(cr, spec); len(hard) > 0 {
		objs = append(objs, &corev1.ResourceQuota{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ResourceQuota"},
			ObjectMeta: meta(quotaName),
			Spec:       corev1.ResourceQuotaSpec{Hard: hard},
		})
	}
	objs = append(objs,
		&corev1.LimitRange{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "LimitRange"},
			ObjectMeta: meta(limitRangeName),
			Spec: corev1.LimitRangeSpec{Limits: []corev1.LimitRangeItem{{
				Type: corev1.LimitTypeContainer,
				DefaultRequest: corev1.ResourceList{
					corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("128Mi"),
				},
				Default: corev1.ResourceList{
					corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
			}}},
		},
		// Ingress is limited to the namespace itself and the KServe namespace. NetworkPolicies are
		// additive, so a team that needs a gateway namespace adds its own policy.
		&networkingv1.NetworkPolicy{
			TypeMeta:   metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
			ObjectMeta: meta(networkPolicy),
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				Ingress: []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{
					{PodSelector: &metav1.LabelSelector{}},
					{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": r.KServeNamespace}}},
				}}},
			},
		},
		// spec.namespaces[] carries no subjects, so the binding targets one group per namespace.
		&rbacv1.RoleBinding{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: meta(teamEditRole),
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: teamEditRole},
			Subjects:   []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "Group", Name: "kserve-platform:" + spec.Name + ":editors"}},
		},
	)
	return objs
}

// quotaHard lists the quota entries. The GPU entry exists only when gpu.enabled is set.
func quotaHard(cr *platformv1alpha1.KServePlatform, spec platformv1alpha1.NamespaceSpec) corev1.ResourceList {
	hard := corev1.ResourceList{}
	q := spec.Quota
	if q == nil {
		return hard
	}
	if q.CPU != nil {
		hard[corev1.ResourceRequestsCPU] = *q.CPU
	}
	if q.Memory != nil {
		hard[corev1.ResourceRequestsMemory] = *q.Memory
	}
	if q.GPU != nil && cr.Spec.GPU.Enabled {
		name := cr.Spec.GPU.ResourceName
		if name == "" {
			name = defaultGPUQuota
		}
		hard[corev1.ResourceName("requests."+name)] = *q.GPU
	}
	return hard
}
