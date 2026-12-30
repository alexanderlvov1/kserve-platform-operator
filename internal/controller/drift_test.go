package controller

import (
	"errors"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm/fake"
)

const controllerDeployment = "kserve-controller-manager"

func deleteControllerDeployment() {
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: controllerDeployment, Namespace: testKServeNS}}
	Expect(k8sClient.Delete(ctx, d)).To(Succeed())
}

func getControllerDeployment() error {
	return k8sClient.Get(ctx, types.NamespacedName{Name: controllerDeployment, Namespace: testKServeNS}, &appsv1.Deployment{})
}

var _ = Describe("Drift repair [AC4]", func() {
	BeforeEach(func() {
		resetCluster()
		ensureNamespace(testKServeNS)
		installCertManagerFixture()
	})
	AfterEach(resetCluster)

	It("[AC4] recreates a deleted Helm-managed object, emits DriftRepaired and records it", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		h.events()

		deleteControllerDeployment()
		Expect(getControllerDeployment()).NotTo(Succeed())
		h.reconcile()

		Expect(getControllerDeployment()).To(Succeed())
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartResources)).To(HaveLen(1))
		Expect(hasEvent(h.events(), "DriftRepaired")).To(BeTrue())
		cr := getPlatform()
		Expect(cr.Status.LastDriftRepair).NotTo(BeNil())
		Expect(cr.Status.LastDriftRepair.Objects).To(ConsistOf("Deployment " + testKServeNS + "/" + controllerDeployment))

		setAvailable(testKServeNS, true)
		h.reconcile()
		expectCond(getPlatform(), platformv1alpha1.ConditionReady, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)
	})

	It("[AC4] retries a failed same-version drift repair only after the backoff", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()

		deleteControllerDeployment()
		h.fake.FailNext(fake.OpUpgrade, helm.ChartResources, errors.New("repair exploded"))
		h.reconcile()
		expectCond(getPlatform(), platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonDriftRepairFailed)
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartResources)).To(HaveLen(1))

		for range 3 {
			h.clock.Advance(10 * time.Second)
			h.reconcile()
		}
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartResources)).To(HaveLen(1), "no retry inside the backoff window")

		h.clock.Advance(2 * time.Minute)
		h.reconcile()
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartResources)).To(HaveLen(2))
		Expect(getControllerDeployment()).To(Succeed())
	})

	It("[AC4] recreates a deleted object of the kserve-runtime-configs release", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()

		rt := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "kserve-runtime-fixture", Namespace: testKServeNS}}
		Expect(k8sClient.Delete(ctx, rt)).To(Succeed())
		h.reconcile()

		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: rt.Name, Namespace: rt.Namespace}, rt)).To(Succeed())
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartRuntimeConfigs)).To(HaveLen(1))
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartResources)).To(BeEmpty())
		Expect(getPlatform().Status.LastDriftRepair.Objects).To(ConsistOf("ConfigMap " + testKServeNS + "/kserve-runtime-fixture"))
	})

	It("[AC4] repairs an object that lost the managed label", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()

		d := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: controllerDeployment, Namespace: testKServeNS}, d)).To(Succeed())
		delete(d.Labels, ManagedLabel)
		Expect(k8sClient.Update(ctx, d)).To(Succeed())
		h.reconcile()

		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: controllerDeployment, Namespace: testKServeNS}, d)).To(Succeed())
		Expect(d.Labels).To(HaveKeyWithValue(ManagedLabel, valueTrue))
		Expect(getPlatform().Status.LastDriftRepair).NotTo(BeNil())
	})

	It("[AC4] recreates a deleted bootstrap ResourceQuota", func() {
		h := newHarness()
		cpu := resource.MustParse("2")
		createPlatform(func(cr *platformv1alpha1.KServePlatform) {
			cr.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: "ac4-team", Quota: &platformv1alpha1.NamespaceQuota{CPU: &cpu}}}
		})
		h.installAndReady()
		key := types.NamespacedName{Name: quotaName, Namespace: "ac4-team"}
		rq := &corev1.ResourceQuota{}
		Expect(k8sClient.Get(ctx, key, rq)).To(Succeed())
		Expect(rq.Labels).To(HaveKeyWithValue(BootstrappedByLabel, SingletonName))

		Expect(k8sClient.Delete(ctx, rq)).To(Succeed())
		h.reconcile()
		Expect(k8sClient.Get(ctx, key, rq)).To(Succeed())
		Expect(rq.Spec.Hard).To(HaveKey(corev1.ResourceRequestsCPU))
	})

	It("[AC4] does not increase the release revision on a no-drift reconcile", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		before, err := h.fake.Status(ctx, helm.ChartResources)
		Expect(err).NotTo(HaveOccurred())

		for range 3 {
			h.reconcile()
		}
		after, err := h.fake.Status(ctx, helm.ChartResources)
		Expect(err).NotTo(HaveOccurred())
		Expect(after.Latest.Number).To(Equal(before.Latest.Number))
		Expect(h.fake.Count(fake.OpUpgrade)).To(BeZero())
		Expect(h.fake.Count(fake.OpRollback)).To(BeZero())
	})

	It("[AC4] reports DriftRepairFailed when the repair Upgrade fails, never rolls back, and retries", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()

		deleteControllerDeployment()
		h.fake.FailNext(fake.OpUpgrade, helm.ChartResources, errors.New("repair exploded"))
		h.reconcile()

		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonDriftRepairFailed)
		expectCond(cr, platformv1alpha1.ConditionReady, metav1.ConditionFalse, platformv1alpha1.ReasonDriftRepairFailed)
		Expect(h.fake.Count(fake.OpRollback)).To(BeZero())

		h.clock.Advance(2 * time.Minute)
		h.reconcile()
		Expect(h.fake.Count(fake.OpRollback)).To(BeZero(), "a failed repair is retried, not rolled back")
		Expect(getControllerDeployment()).To(Succeed())
		setAvailable(testKServeNS, true)
		h.reconcile()
		expectCond(getPlatform(), platformv1alpha1.ConditionReady, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)
		Expect(h.fake.Count(fake.OpRollback)).To(BeZero())
	})

	It("[AC4] upgrades the release when deployment mode values change at the same version", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		Expect(h.fake.Count(fake.OpUpgrade)).To(BeZero())

		createCRD("serving.knative.dev", "services", "Service")
		createCRD("networking.istio.io", "gateways", "Gateway")
		cr := getPlatform()
		cr.Spec.DeploymentMode = platformv1alpha1.DeploymentModeServerless
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		h.reconcile()

		ups := opsOf(h, fake.OpUpgrade, helm.ChartResources)
		Expect(ups).To(HaveLen(1))
		Expect(slices.Contains(h.fake.CallOps(), "Upgrade/"+helm.ChartCRD)).To(BeFalse())
		kserve := ups[0].Request.Values["kserve"].(map[string]any)["controller"].(map[string]any)
		Expect(kserve["deploymentMode"]).To(Equal("Knative"))
		expectCond(getPlatform(), platformv1alpha1.ConditionProgressing, metav1.ConditionTrue, platformv1alpha1.ReasonUpgrading)

		setAvailable(testKServeNS, true)
		h.reconcile()
		h.reconcile()
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartResources)).To(HaveLen(1), "values now match; no further Upgrade")
		expectCond(getPlatform(), platformv1alpha1.ConditionReady, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)
	})
})
