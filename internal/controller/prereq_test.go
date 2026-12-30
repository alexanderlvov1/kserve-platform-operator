package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm/fake"
)

var _ = Describe("Prerequisites block Ready [AC6]", func() {
	BeforeEach(func() {
		resetCluster()
		ensureNamespace(testKServeNS)
		ensureNamespace(testCertManagerNS)
	})
	AfterEach(resetCluster)

	expectBlocked := func(h *harness, missing string) {
		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionReady, metav1.ConditionFalse, platformv1alpha1.ReasonPrerequisitesMissing)
		expectCond(cr, platformv1alpha1.ConditionPrerequisitesSatisfied, metav1.ConditionFalse, platformv1alpha1.ReasonPrerequisitesMissing)
		Expect(h.fake.Calls).To(BeEmpty(), "no Helm call of any kind")
		Expect(h.fake.Count(fake.OpInstall) + h.fake.Count(fake.OpUpgrade)).To(BeZero())
		Expect(managedObjects()).To(BeZero())
		found := false
		for _, p := range cr.Status.Prerequisites {
			if p.Name == missing {
				found = true
				Expect(p.Required).To(BeTrue())
				Expect(p.Satisfied).To(BeFalse())
			}
		}
		Expect(found).To(BeTrue(), "prerequisite %s reported", missing)
	}

	It("[AC6] blocks with the cert-manager CRD absent and installs nothing", func() {
		h := newHarness()
		createPlatform(nil)
		h.reconcile()
		expectBlocked(h, prereqCertManagerCRD)
	})

	It("[AC6] blocks while the cert-manager webhook is not Available", func() {
		h := newHarness()
		installCertManagerFixture()
		setAvailable(testCertManagerNS, false)
		createPlatform(nil)
		h.reconcile()
		expectBlocked(h, prereqCertManagerWebhook)
	})

	It("[AC6] blocks Serverless without the Knative Serving CRD", func() {
		h := newHarness()
		installCertManagerFixture()
		createPlatform(func(cr *platformv1alpha1.KServePlatform) {
			cr.Spec.DeploymentMode = platformv1alpha1.DeploymentModeServerless
		})
		h.reconcile()
		expectBlocked(h, prereqKnativeServing)
	})

	It("[AC6] blocks Serverless without a networking layer", func() {
		h := newHarness()
		installCertManagerFixture()
		createCRD("serving.knative.dev", "services", "Service")
		createPlatform(func(cr *platformv1alpha1.KServePlatform) {
			cr.Spec.DeploymentMode = platformv1alpha1.DeploymentModeServerless
		})
		h.reconcile()
		expectBlocked(h, prereqKnativeNetworking)
	})

	It("[AC6] blocks observability without the ServiceMonitor CRD and reports ObservabilityReady=False", func() {
		h := newHarness()
		installCertManagerFixture()
		createPlatform(func(cr *platformv1alpha1.KServePlatform) { cr.Spec.Observability.Enabled = true })
		h.reconcile()
		expectBlocked(h, prereqPrometheus)
		expectCond(getPlatform(), platformv1alpha1.ConditionObservabilityReady, metav1.ConditionFalse, platformv1alpha1.ReasonPrerequisitesMissing)
	})

	It("[AC6] blocks the enterprise profile without the Gateway API CRDs", func() {
		h := newHarness()
		installCertManagerFixture()
		createPlatform(func(cr *platformv1alpha1.KServePlatform) { cr.Spec.Profile = platformv1alpha1.ProfileEnterprise })
		h.reconcile()
		expectBlocked(h, prereqGatewayAPI)
	})

	It("[AC6] proceeds to install once the missing prerequisite appears", func() {
		h := newHarness()
		createPlatform(nil)
		h.reconcile()
		Expect(h.fake.Calls).To(BeEmpty())

		installCertManagerFixture()
		h.reconcile()
		Expect(h.fake.Count(fake.OpInstall)).To(Equal(2))
		expectCond(getPlatform(), platformv1alpha1.ConditionPrerequisitesSatisfied, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)

		list := &appsv1.DeploymentList{}
		Expect(k8sClient.List(ctx, list, client.MatchingLabels{ManagedLabel: valueTrue})).To(Succeed())
		Expect(list.Items).NotTo(BeEmpty())
	})
})
