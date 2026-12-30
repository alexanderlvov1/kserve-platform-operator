package controller

import (
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm/fake"
)

// createInferenceService installs a v1beta1 InferenceService CRD fixture and one object.
func createInferenceService(namespace string) {
	crd := fixtureCRD("serving.kserve.io", "inferenceservices", "InferenceService")
	crd.Spec.Versions[0].Name = "v1beta1"
	if err := k8sClient.Create(ctx, crd); err != nil {
		Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
	}
	ensureNamespace(namespace)
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "serving.kserve.io/v1beta1", "kind": "InferenceService",
		"metadata": map[string]any{"name": "iris", "namespace": namespace},
		"spec":     map[string]any{},
	}}
	Eventually(func() error { return k8sClient.Create(ctx, u) }).Should(Succeed())
}

// mutating returns the ordered Install/Upgrade/Rollback/Uninstall calls after index from.
func mutating(h *harness, from int) []string {
	var out []string
	for _, c := range h.fake.Calls[from:] {
		if c.Op != fake.OpStatus && c.Op != fake.OpManifest {
			out = append(out, c.Op+"/"+c.Name)
		}
	}
	return out
}

func annotateDeleteCRDs(value string) {
	cr := getPlatform()
	cr.Annotations = map[string]string{DeleteCRDsAnnotation: value}
	Expect(k8sClient.Update(ctx, cr)).To(Succeed())
}

func deletePlatform() {
	Expect(k8sClient.Delete(ctx, getPlatform())).To(Succeed())
}

func platformGone() bool {
	err := k8sClient.Get(ctx, types.NamespacedName{Name: SingletonName}, &platformv1alpha1.KServePlatform{})
	return apierrors.IsNotFound(err)
}

var _ = Describe("Uninstall safety [AC7u]", func() {
	BeforeEach(func() {
		resetCluster()
		ensureNamespace(testKServeNS)
		installCertManagerFixture()
	})
	AfterEach(resetCluster)

	It("[AC7u] blocks deletion while InferenceServices exist, unless allow-orphan-isvcs is set", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		Expect(getPlatform().Finalizers).To(ContainElement(Finalizer))
		createInferenceService("ac7-team")
		from := len(h.fake.Calls)

		deletePlatform()
		h.reconcile()

		cr := getPlatform()
		Expect(cr.Finalizers).To(ContainElement(Finalizer))
		expectCond(cr, platformv1alpha1.ConditionReady, metav1.ConditionFalse, platformv1alpha1.ReasonUninstallBlocked)
		Expect(cond(cr, platformv1alpha1.ConditionReady).Message).To(And(ContainSubstring("1 InferenceService"), ContainSubstring("ac7-team")))
		Expect(mutating(h, from)).To(BeEmpty())
		Expect(hasEvent(h.events(), platformv1alpha1.ReasonUninstallBlocked)).To(BeTrue())

		cr.Annotations = map[string]string{AllowOrphanISVCsAnnotation: valueTrue}
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		h.reconcile()
		Expect(mutating(h, from)).To(Equal([]string{"Uninstall/" + helm.ChartRuntimeConfigs, "Uninstall/" + helm.ChartResources}))
		Expect(platformGone()).To(BeTrue())
	})

	It("[AC7u] without delete-crds uninstalls the runtime configs and kserve-resources only and keeps the namespaces", func() {
		h := newHarness()
		createPlatform(func(cr *platformv1alpha1.KServePlatform) {
			cr.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: "ac7-keep"}}
		})
		h.installAndReady()
		from := len(h.fake.Calls)

		deletePlatform()
		h.reconcile()

		Expect(mutating(h, from)).To(Equal([]string{"Uninstall/" + helm.ChartRuntimeConfigs, "Uninstall/" + helm.ChartResources}))
		Expect(platformGone()).To(BeTrue())
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "ac7-keep"}, &metav1.PartialObjectMetadata{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"}})).To(Succeed())
	})

	It("[AC7u] ignores a delete-crds annotation whose value is not the object's metadata.uid", func() {
		for _, value := range []string{valueTrue, "00000000-0000-0000-0000-000000000000"} {
			h := newHarness()
			createPlatform(nil)
			h.installAndReady()
			annotateDeleteCRDs(value)
			createCRD("serving.kserve.io", "trainedmodels", "TrainedModel")
			from := len(h.fake.Calls)
			h.events()

			deletePlatform()
			h.reconcile()

			Expect(mutating(h, from)).To(Equal([]string{"Uninstall/" + helm.ChartRuntimeConfigs, "Uninstall/" + helm.ChartResources}), value)
			Expect(hasEvent(h.events(), "DeleteCRDsIgnored")).To(BeTrue(), value)
			Expect(platformGone()).To(BeTrue())
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "trainedmodels.serving.kserve.io"}, fixtureCRD("serving.kserve.io", "trainedmodels", "TrainedModel"))).To(Succeed(), "the CRD is kept")
			resetCluster()
			ensureNamespace(testKServeNS)
			installCertManagerFixture()
		}
	})

	It("[AC7u] with delete-crds equal to metadata.uid runs Upgrade(StripKeep) -> Uninstall(runtime configs) -> Uninstall(resources) -> Uninstall(crd), then deletes leftover CRDs", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		annotateDeleteCRDs(string(getPlatform().UID))
		h.reconcile()
		for _, c := range h.fake.Calls {
			if c.Name == helm.ChartCRD && (c.Op == fake.OpInstall || c.Op == fake.OpUpgrade) {
				Expect(c.Request.StripKeep).To(BeFalse(), "normal renders keep the annotation even with delete-crds set")
			}
		}
		createCRD("serving.kserve.io", "trainedmodels", "TrainedModel")
		from := len(h.fake.Calls)

		deletePlatform()
		h.reconcile()

		Expect(mutating(h, from)).To(Equal([]string{
			"Upgrade/" + helm.ChartCRD, "Uninstall/" + helm.ChartRuntimeConfigs, "Uninstall/" + helm.ChartResources, "Uninstall/" + helm.ChartCRD,
		}))
		upgrade := h.fake.Calls[slices.IndexFunc(h.fake.Calls[from:], func(c fake.Call) bool { return c.Op == fake.OpUpgrade })+from]
		Expect(upgrade.Request.StripKeep).To(BeTrue())
		Expect(platformGone()).To(BeTrue())
		Eventually(func() bool {
			err := k8sClient.Get(ctx, types.NamespacedName{Name: "trainedmodels.serving.kserve.io"}, fixtureCRD("serving.kserve.io", "trainedmodels", "TrainedModel"))
			return apierrors.IsNotFound(err)
		}).Should(BeTrue(), strings.Join(h.fake.CallOps(), ","))
	})
})
