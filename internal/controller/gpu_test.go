package controller

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
)

const gpuTestNodeLabel = "test.kserveplatform.io/gpu-node"

// createGPUNode registers a Node that advertises resourceName (or nothing when empty).
func createGPUNode(name, resourceName string) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{gpuTestNodeLabel: valueTrue}}}
	Expect(k8sClient.Create(ctx, node)).To(Succeed())
	if resourceName == "" {
		return
	}
	node.Status.Capacity = corev1.ResourceList{corev1.ResourceName(resourceName): resource.MustParse("1")}
	Expect(k8sClient.Status().Update(ctx, node)).To(Succeed())
}

func gpuPrerequisite() platformv1alpha1.PrerequisiteStatus {
	for _, p := range getPlatform().Status.Prerequisites {
		if p.Name == prereqGPU {
			return p
		}
	}
	Fail("prerequisite " + prereqGPU + " not present")
	return platformv1alpha1.PrerequisiteStatus{}
}

// These specs exercise the GPU logic against the API server only. They fake the node's advertised
// resource and run no GPU workload, so they are not hardware verification.
var _ = Describe("GPU vendor neutrality [AC11]", func() {
	BeforeEach(func() {
		resetCluster()
		ensureNamespace(testKServeNS)
		installCertManagerFixture()
	})
	AfterEach(func() {
		resetCluster()
		Expect(k8sClient.DeleteAllOf(ctx, &corev1.Node{}, client.MatchingLabels{gpuTestNodeLabel: valueTrue})).To(Succeed())
	})

	for _, name := range vendorGPUResources {
		// Bootstrapped namespaces outlive specs, so each spec needs its own.
		ns := "ac11-" + strings.NewReplacer(".", "-", "/", "-").Replace(name)
		It("[AC11] reports "+name+" as advertised when a node advertises it", func() {
			h := newHarness()
			createGPUNode("gpu-node", name)
			createPlatform(func(cr *platformv1alpha1.KServePlatform) {
				cr.Spec.GPU = platformv1alpha1.GPUSpec{Enabled: true, ResourceName: name}
			})
			h.installAndReady()
			gpu := gpuPrerequisite()
			Expect(gpu.Required).To(BeFalse())
			Expect(gpu.Satisfied).To(BeTrue())
			Expect(gpu.Message).To(ContainSubstring(name))
		})

		It("[AC11] reports "+name+" as unsatisfied without blocking Ready when no node advertises it", func() {
			h := newHarness()
			createGPUNode("plain-node", "")
			createPlatform(func(cr *platformv1alpha1.KServePlatform) {
				cr.Spec.GPU = platformv1alpha1.GPUSpec{Enabled: true, ResourceName: name}
			})
			h.installAndReady()
			gpu := gpuPrerequisite()
			Expect(gpu.Required).To(BeFalse())
			Expect(gpu.Satisfied).To(BeFalse())
			Expect(gpu.Message).To(ContainSubstring(name))
		})

		It("[AC11] does not treat another vendor's resource as "+name, func() {
			h := newHarness()
			other := amdGPU
			if name == other {
				other = defaultGPUQuota
			}
			createGPUNode("other-vendor-node", other)
			createPlatform(func(cr *platformv1alpha1.KServePlatform) {
				cr.Spec.GPU = platformv1alpha1.GPUSpec{Enabled: true, ResourceName: name}
			})
			h.installAndReady()
			Expect(gpuPrerequisite().Satisfied).To(BeFalse())
		})

		It("[AC11] uses "+name+" for the namespace ResourceQuota entry", func() {
			h := newHarness()
			gpuQty := resource.MustParse("2")
			createPlatform(func(cr *platformv1alpha1.KServePlatform) {
				cr.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: ns, Quota: &platformv1alpha1.NamespaceQuota{GPU: &gpuQty}}}
				cr.Spec.GPU = platformv1alpha1.GPUSpec{Enabled: true, ResourceName: name}
			})
			h.installAndReady()
			rq := &corev1.ResourceQuota{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: quotaName}, rq)).To(Succeed())
			Expect(rq.Spec.Hard).To(HaveKey(corev1.ResourceName("requests." + name)))
			for key := range rq.Spec.Hard {
				if key == corev1.ResourceName("requests."+name) {
					continue
				}
				Expect(string(key)).NotTo(ContainSubstring("gpu"), "unexpected GPU-like quota key")
			}
		})
	}

	It("[AC11] omits the GPU quota entry when gpu.enabled is false, whatever the resource name", func() {
		h := newHarness()
		gpuQty, cpuQty := resource.MustParse("2"), resource.MustParse("4")
		createPlatform(func(cr *platformv1alpha1.KServePlatform) {
			cr.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: "ac11-off", Quota: &platformv1alpha1.NamespaceQuota{CPU: &cpuQty, GPU: &gpuQty}}}
			cr.Spec.GPU = platformv1alpha1.GPUSpec{ResourceName: amdGPU}
		})
		h.installAndReady()
		rq := &corev1.ResourceQuota{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: "ac11-off", Name: quotaName}, rq)).To(Succeed())
		Expect(rq.Spec.Hard).NotTo(HaveKey(corev1.ResourceName("requests." + amdGPU)))
	})
})
