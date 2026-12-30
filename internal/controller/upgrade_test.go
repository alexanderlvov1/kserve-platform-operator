package controller

import (
	"errors"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm/fake"
)

func opsOf(h *harness, op, name string) []fake.Call {
	var out []fake.Call
	for _, c := range h.fake.Calls {
		if c.Op == op && c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

func hasEvent(events []string, reason string) bool {
	return slices.ContainsFunc(events, func(e string) bool { return strings.Contains(e, reason) })
}

var _ = Describe("Upgrade, rollback and recovery [AC3]", func() {
	BeforeEach(func() {
		resetCluster()
		ensureNamespace(testKServeNS)
		installCertManagerFixture()
	})
	AfterEach(resetCluster)

	It("[AC3] rolls kserve-resources back after a failed upgrade, never rolls back kserve-crd, and does not retry in a loop", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		before, err := h.fake.Status(ctx, helm.ChartResources)
		Expect(err).NotTo(HaveOccurred())
		oldRevision := before.Deployed.Number
		h.events()

		setVersion("v0.21.9")
		h.fake.FailNext(fake.OpUpgrade, helm.ChartResources, errors.New("upgrade exploded"))
		h.reconcile()

		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionReady, metav1.ConditionFalse, platformv1alpha1.ReasonUpgradeFailed)
		expectCond(cr, platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonUpgradeFailed)
		Expect(cr.Status.InstalledVersion).To(Equal("v0.21.0"))
		Expect(opsOf(h, fake.OpRollback, helm.ChartResources)).To(HaveLen(1))
		Expect(opsOf(h, fake.OpRollback, helm.ChartResources)[0].Revision).To(Equal(oldRevision))
		Expect(opsOf(h, fake.OpRollback, helm.ChartCRD)).To(BeEmpty())
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartCRD)).To(HaveLen(1), "kserve-crd stays at the new version")
		Expect(hasEvent(h.events(), "Warning RolledBack")).To(BeTrue())
		Expect(cr.Status.LastFailedUpgrade).NotTo(BeNil())
		Expect(cr.Status.LastFailedUpgrade.Version).To(Equal("v0.21.9"))
		Expect(cr.Status.LastFailedUpgrade.Generation).To(Equal(cr.Generation))

		// Same generation, inside the backoff window: zero further Upgrade or Rollback calls.
		upgrades, rollbacks := h.fake.Count(fake.OpUpgrade), h.fake.Count(fake.OpRollback)
		for range 3 {
			h.clock.Advance(10 * time.Second)
			h.reconcile()
		}
		Expect(h.fake.Count(fake.OpUpgrade)).To(Equal(upgrades))
		Expect(h.fake.Count(fake.OpRollback)).To(Equal(rollbacks))
		expectCond(getPlatform(), platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonUpgradeFailed)

		// Backoff expiry allows exactly one new attempt.
		h.clock.Advance(2 * time.Minute)
		h.fake.FailNext(fake.OpUpgrade, helm.ChartResources, errors.New("still broken"))
		h.reconcile()
		Expect(h.fake.Count(fake.OpUpgrade)).To(Equal(upgrades + 1))
		Expect(h.fake.Count(fake.OpRollback)).To(Equal(rollbacks + 1))
		Expect(getPlatform().Status.LastFailedUpgrade.Attempts).To(BeEquivalentTo(2))
		h.reconcile()
		Expect(h.fake.Count(fake.OpUpgrade)).To(Equal(upgrades + 1))

		// A generation bump allows exactly one new attempt, which now succeeds.
		setVersion("v0.21.10")
		h.reconcile()
		Expect(h.fake.Count(fake.OpUpgrade)).To(Equal(upgrades+2+1), "one crd upgrade and one resources upgrade")
		setAvailable(testKServeNS, true)
		h.reconcile() // upgrades kserve-runtime-configs
		h.reconcile()
		cr = getPlatform()
		expectCond(cr, platformv1alpha1.ConditionReady, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)
		Expect(cr.Status.InstalledVersion).To(Equal("v0.21.10"))
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartRuntimeConfigs)).To(HaveLen(1))
		Expect(cr.Status.LastFailedUpgrade).To(BeNil())
	})

	It("[AC3] retries a failed kserve-crd upgrade once per backoff expiry and per generation, without growing Attempts", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		setVersion("v0.21.9")
		h.fake.FailNext(fake.OpUpgrade, helm.ChartCRD, errors.New("crd upgrade exploded"))
		h.reconcile()

		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonUpgradeFailed)
		Expect(cr.Status.LastFailedUpgrade.Attempts).To(BeEquivalentTo(1))
		crdUpgrades := func() int { return len(opsOf(h, fake.OpUpgrade, helm.ChartCRD)) }
		Expect(crdUpgrades()).To(Equal(1))
		Expect(opsOf(h, fake.OpRollback, helm.ChartCRD)).To(BeEmpty(), "kserve-crd is forward-only")

		for range 5 {
			h.clock.Advance(5 * time.Second)
			h.reconcile()
		}
		Expect(crdUpgrades()).To(Equal(1), "no retry inside the backoff window")
		Expect(getPlatform().Status.LastFailedUpgrade.Attempts).To(BeEquivalentTo(1), "repeated events do not count as attempts")

		h.clock.Advance(2 * time.Minute)
		h.fake.FailNext(fake.OpUpgrade, helm.ChartCRD, errors.New("still broken"))
		h.reconcile()
		Expect(crdUpgrades()).To(Equal(2), "exactly one retry after the backoff")
		Expect(getPlatform().Status.LastFailedUpgrade.Attempts).To(BeEquivalentTo(2))
		h.reconcile()
		h.reconcile()
		Expect(crdUpgrades()).To(Equal(2))
		Expect(getPlatform().Status.LastFailedUpgrade.Attempts).To(BeEquivalentTo(2))

		setVersion("v0.21.10")
		h.fake.FailNext(fake.OpUpgrade, helm.ChartCRD, errors.New("broken again"))
		h.reconcile()
		Expect(crdUpgrades()).To(Equal(3), "one attempt after a generation bump")
		Expect(getPlatform().Status.LastFailedUpgrade.Attempts).To(BeEquivalentTo(1))
		h.reconcile()
		Expect(crdUpgrades()).To(Equal(3))
		Expect(h.fake.Count(fake.OpRollback)).To(BeZero())
	})

	It("[AC3] does not hammer Rollback when kserve-resources is ReleaseStuck", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		setVersion("v0.21.9")
		h.fake.FailNext(fake.OpUpgrade, helm.ChartResources, errors.New("upgrade exploded"))
		h.fake.FailNext(fake.OpRollback, helm.ChartResources, errors.New("rollback exploded"))
		h.reconcile()
		expectCond(getPlatform(), platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonReleaseStuck)
		Expect(h.fake.Count(fake.OpRollback)).To(Equal(1))

		for range 5 {
			h.clock.Advance(5 * time.Second)
			h.reconcile()
		}
		Expect(h.fake.Count(fake.OpRollback)).To(Equal(1))
		Expect(h.fake.Count(fake.OpUpgrade)).To(Equal(2), "one crd upgrade and the failed resources upgrade")
		Expect(getPlatform().Status.LastFailedUpgrade.Attempts).To(BeEquivalentTo(1))

		h.clock.Advance(2 * time.Minute)
		h.reconcile()
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartResources)).To(HaveLen(2), "retried through Upgrade after the backoff")
		Expect(h.fake.Count(fake.OpRollback)).To(Equal(1))
	})

	It("[AC3] rolls a values-only change back to the previous revision of the same appVersion", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		before, err := h.fake.Status(ctx, helm.ChartResources)
		Expect(err).NotTo(HaveOccurred())

		createCRD("serving.knative.dev", "services", "Service")
		createCRD("networking.istio.io", "gateways", "Gateway")
		cr := getPlatform()
		cr.Spec.DeploymentMode = platformv1alpha1.DeploymentModeServerless
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		h.reconcile()
		Expect(opsOf(h, fake.OpUpgrade, helm.ChartResources)).To(HaveLen(1))
		setAvailable(testKServeNS, false)
		h.reconcile()
		h.clock.Advance(11 * time.Minute)
		h.reconcile()

		rb := opsOf(h, fake.OpRollback, helm.ChartResources)
		Expect(rb).To(HaveLen(1))
		Expect(rb[0].Revision).To(Equal(before.Deployed.Number))
		expectCond(getPlatform(), platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonUpgradeFailed)
	})

	It("[AC3] counts the readiness timeout from the start of each attempt", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		// A stale Progressing=True from long ago must not make the new attempt time out at once.
		cr := getPlatform()
		for i := range cr.Status.Conditions {
			if cr.Status.Conditions[i].Type == platformv1alpha1.ConditionProgressing {
				cr.Status.Conditions[i].Status = metav1.ConditionTrue
				cr.Status.Conditions[i].Reason = platformv1alpha1.ReasonUpgrading
				cr.Status.Conditions[i].LastTransitionTime = metav1.NewTime(h.clock.Now().Add(-time.Hour))
			}
		}
		Expect(k8sClient.Status().Update(ctx, cr)).To(Succeed())
		setVersion("v0.21.9")
		h.reconcile()
		setAvailable(testKServeNS, false)
		h.reconcile()
		Expect(h.fake.Count(fake.OpRollback)).To(BeZero())
		since := cond(getPlatform(), platformv1alpha1.ConditionProgressing).LastTransitionTime.Time
		Expect(h.clock.Now().Sub(since)).To(BeNumerically("<", time.Minute))
	})

	It("[AC3] installs kserve-runtime-configs only after kserve-resources is ready and retries a failed install after the backoff", func() {
		h := newHarness()
		createPlatform(nil)
		h.reconcile()
		Expect(opsOf(h, fake.OpInstall, helm.ChartRuntimeConfigs)).To(BeEmpty(), "not before the workloads are ready")

		setAvailable(testKServeNS, true)
		h.fake.FailNext(fake.OpInstall, helm.ChartRuntimeConfigs, errors.New("runtime install exploded"))
		h.reconcile()
		expectCond(getPlatform(), platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonInstallFailed)
		Expect(opsOf(h, fake.OpUninstall, helm.ChartRuntimeConfigs)).To(HaveLen(1))
		Expect(h.fake.Count(fake.OpRollback)).To(BeZero())

		h.reconcile()
		Expect(opsOf(h, fake.OpInstall, helm.ChartRuntimeConfigs)).To(HaveLen(1), "no retry inside the backoff window")
		h.clock.Advance(2 * time.Minute)
		h.reconcile()
		Expect(opsOf(h, fake.OpInstall, helm.ChartRuntimeConfigs)).To(HaveLen(2))
		h.reconcile()
		expectCond(getPlatform(), platformv1alpha1.ConditionReady, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)
		Expect(getPlatform().Status.LastFailedUpgrade).To(BeNil())
	})

	It("[AC3] rolls kserve-runtime-configs back to its deployed revision when its upgrade fails", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		before, err := h.fake.Status(ctx, helm.ChartRuntimeConfigs)
		Expect(err).NotTo(HaveOccurred())

		setVersion("v0.21.9")
		h.reconcile()
		setAvailable(testKServeNS, true)
		h.fake.FailNext(fake.OpUpgrade, helm.ChartRuntimeConfigs, errors.New("runtime upgrade exploded"))
		h.reconcile()

		rb := opsOf(h, fake.OpRollback, helm.ChartRuntimeConfigs)
		Expect(rb).To(HaveLen(1))
		Expect(rb[0].Revision).To(Equal(before.Deployed.Number))
		expectCond(getPlatform(), platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonUpgradeFailed)
		Expect(opsOf(h, fake.OpRollback, helm.ChartResources)).To(BeEmpty())
	})

	It("[AC3] uninstalls a failed first install and retries it after the backoff", func() {
		h := newHarness()
		createPlatform(nil)
		h.fake.FailNext(fake.OpInstall, helm.ChartResources, errors.New("install exploded"))
		h.reconcile()

		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonInstallFailed)
		expectCond(cr, platformv1alpha1.ConditionReady, metav1.ConditionFalse, platformv1alpha1.ReasonInstallFailed)
		Expect(h.fake.CallOps()).To(ContainElement("Uninstall/" + helm.ChartResources))
		Expect(opsOf(h, fake.OpInstall, helm.ChartResources)).To(HaveLen(1))

		h.reconcile()
		Expect(opsOf(h, fake.OpInstall, helm.ChartResources)).To(HaveLen(1), "no retry inside the backoff window")

		h.clock.Advance(2 * time.Minute)
		h.reconcile()
		Expect(opsOf(h, fake.OpInstall, helm.ChartResources)).To(HaveLen(2), "retried after backoff")
		expectCond(getPlatform(), platformv1alpha1.ConditionProgressing, metav1.ConditionTrue, platformv1alpha1.ReasonInstalling)
	})

	It("[AC3] rolls back a pending-upgrade release past the timeout", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		deployed, err := h.fake.Status(ctx, helm.ChartResources)
		Expect(err).NotTo(HaveOccurred())
		h.fake.Seed(helm.ChartResources, helm.StatusPendingUpgrade, "v0.21.9")

		h.reconcile()
		Expect(h.fake.Count(fake.OpRollback)).To(BeZero(), "not before the timeout")
		expectCond(getPlatform(), platformv1alpha1.ConditionProgressing, metav1.ConditionTrue, platformv1alpha1.ReasonUpgrading)

		h.clock.Advance(11 * time.Minute)
		h.reconcile()
		rb := opsOf(h, fake.OpRollback, helm.ChartResources)
		Expect(rb).To(HaveLen(1))
		Expect(rb[0].Revision).To(Equal(deployed.Deployed.Number))
		expectCond(getPlatform(), platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonRecoveredPendingRelease)
	})

	It("[AC3] uninstalls a pending-install release past the timeout and installs again", func() {
		h := newHarness()
		createPlatform(nil)
		h.fake.Seed(helm.ChartCRD, helm.StatusDeployed, "v0.21.0")
		h.fake.Seed(helm.ChartResources, helm.StatusPendingInstall, "v0.21.0")

		h.reconcile()
		Expect(h.fake.Count(fake.OpUninstall)).To(BeZero())

		h.clock.Advance(11 * time.Minute)
		h.reconcile()
		Expect(opsOf(h, fake.OpUninstall, helm.ChartResources)).To(HaveLen(1))
		expectCond(getPlatform(), platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonReleaseStuck)

		h.reconcile()
		Expect(opsOf(h, fake.OpInstall, helm.ChartResources)).To(HaveLen(1))
	})

	It("[AC3] rolls back an upgrade whose workloads never become ready within the readiness timeout", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		setVersion("v0.21.9")
		h.reconcile() // upgrade issued; Deployments are still Available from before
		setAvailable(testKServeNS, false)
		h.reconcile()
		Expect(h.fake.Count(fake.OpRollback)).To(BeZero())

		h.clock.Advance(11 * time.Minute)
		h.reconcile()
		Expect(opsOf(h, fake.OpRollback, helm.ChartResources)).To(HaveLen(1))
		Expect(opsOf(h, fake.OpRollback, helm.ChartCRD)).To(BeEmpty())
		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonUpgradeFailed)
		Expect(cr.Status.InstalledVersion).To(Equal("v0.21.0"))
	})

	It("[AC3] rejects a downgrade that bypassed CEL without any Helm mutation", func() {
		h := newHarness()
		createPlatform(nil)
		h.fake.Seed(helm.ChartCRD, helm.StatusDeployed, "v0.21.9")
		h.fake.Seed(helm.ChartResources, helm.StatusDeployed, "v0.21.9")

		h.reconcile()
		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonDowngradeRejected)
		expectCond(cr, platformv1alpha1.ConditionReady, metav1.ConditionFalse, platformv1alpha1.ReasonDowngradeRejected)
		Expect(h.fake.Count(fake.OpInstall) + h.fake.Count(fake.OpUpgrade) + h.fake.Count(fake.OpRollback) + h.fake.Count(fake.OpUninstall)).To(BeZero())
	})

	It("[AC3] compares versions by ordinal, so v0.21.10 is newer than v0.21.9", func() {
		Expect(isDowngrade(testVersions, "v0.21.9", "v0.21.10")).To(BeTrue())
		Expect(isDowngrade(testVersions, "v0.21.10", "v0.21.9")).To(BeFalse())
	})
})
