package controller

import (
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm/fake"
)

var _ = Describe("Status surface [AC2]", func() {
	BeforeEach(func() {
		resetCluster()
		ensureNamespace(testKServeNS)
		installCertManagerFixture()
	})
	AfterEach(resetCluster)

	It("[AC2] reports all five conditions, observedGeneration, installedVersion and prerequisites once ready", func() {
		h := newHarness()
		createPlatform(nil)

		res := h.reconcile()
		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionProgressing, metav1.ConditionTrue, platformv1alpha1.ReasonInstalling)
		Expect(res.RequeueAfter).To(Equal(pollInterval))
		Expect(h.fake.CallOps()).To(ContainElements("Install/"+helm.ChartCRD, "Install/"+helm.ChartResources))

		setAvailable(testKServeNS, true)
		h.reconcile()
		expectCond(getPlatform(), platformv1alpha1.ConditionReady, metav1.ConditionFalse, platformv1alpha1.ReasonInstalling)
		Expect(mutating(h, 0)).To(Equal([]string{
			"Install/" + helm.ChartCRD, "Install/" + helm.ChartResources, "Install/" + helm.ChartRuntimeConfigs,
		}), "kserve-runtime-configs installs after kserve-resources is ready")
		h.reconcile()
		cr = getPlatform()

		for _, t := range conditionTypes {
			c := cond(cr, t)
			Expect(c.ObservedGeneration).To(Equal(cr.Generation), t)
		}
		Expect(cr.Status.ObservedGeneration).To(Equal(cr.Generation))
		expectCond(cr, platformv1alpha1.ConditionReady, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)
		expectCond(cr, platformv1alpha1.ConditionPrerequisitesSatisfied, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)
		expectCond(cr, platformv1alpha1.ConditionProgressing, metav1.ConditionFalse, platformv1alpha1.ReasonReconciled)
		expectCond(cr, platformv1alpha1.ConditionDegraded, metav1.ConditionFalse, platformv1alpha1.ReasonReconciled)
		expectCond(cr, platformv1alpha1.ConditionObservabilityReady, metav1.ConditionTrue, platformv1alpha1.ReasonDisabled)

		st, err := h.fake.Status(ctx, helm.ChartResources)
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Deployed).NotTo(BeNil())
		Expect(cr.Status.InstalledVersion).To(Equal(st.Deployed.AppVersion))

		names := make([]string, 0, len(cr.Status.Prerequisites))
		for _, p := range cr.Status.Prerequisites {
			Expect(p.Satisfied).To(BeTrue(), p.Name)
			names = append(names, p.Name)
		}
		Expect(names).To(ConsistOf(prereqCertManagerCRD, prereqCertManagerWebhook))
	})

	It("[AC2] reports Ready=False NotReady while KServe Deployments are not Available", func() {
		h := newHarness()
		createPlatform(nil)
		h.reconcile()
		setAvailable(testKServeNS, false)
		h.reconcile()
		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionReady, metav1.ConditionFalse, platformv1alpha1.ReasonNotReady)
		expectCond(cr, platformv1alpha1.ConditionProgressing, metav1.ConditionTrue, platformv1alpha1.ReasonInstalling)
	})

	It("[AC2] includes the informational GPU check without blocking Ready", func() {
		h := newHarness()
		createPlatform(func(cr *platformv1alpha1.KServePlatform) { cr.Spec.GPU.Enabled = true })
		h.installAndReady()
		var gpu *platformv1alpha1.PrerequisiteStatus
		for _, p := range getPlatform().Status.Prerequisites {
			if p.Name == prereqGPU {
				gpu = &p
			}
		}
		Expect(gpu).NotTo(BeNil())
		Expect(gpu.Required).To(BeFalse())
		Expect(gpu.Satisfied).To(BeFalse())
		Expect(gpu.Message).To(ContainSubstring("does not verify"))
	})

	It("[AC2] surfaces a Helm status error instead of claiming Ready", func() {
		h := newHarness()
		createPlatform(nil)
		h.fake.FailNext(fake.OpStatus, helm.ChartCRD, errors.New("boom"))
		_, err := h.r.Reconcile(ctx, reconcileRequest())
		Expect(err).To(MatchError(ContainSubstring("boom")))
	})
})
