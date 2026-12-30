package controller

import (
	"context"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
)

// deleteRecorder counts every DELETE the reconciler issues.
type deleteRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (d *deleteRecorder) record(what string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, what)
}

func (d *deleteRecorder) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

// recordingClient wraps the envtest client so that Delete and DeleteAllOf are recorded.
func recordingClient(rec *deleteRecorder) client.Client {
	wc, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme.Scheme})
	Expect(err).NotTo(HaveOccurred())
	return interceptor.NewClient(wc, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			rec.record("Delete " + obj.GetName())
			return c.Delete(ctx, obj, opts...)
		},
		DeleteAllOf: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteAllOfOption) error {
			rec.record("DeleteAllOf")
			return c.DeleteAllOf(ctx, obj, opts...)
		},
	})
}

var _ = Describe("Non-destructive namespace removal [AC5]", func() {
	BeforeEach(func() {
		resetCluster()
		ensureNamespace(testKServeNS)
		installCertManagerFixture()
	})
	AfterEach(resetCluster)

	It("[AC5] bootstraps namespaces, and on removal keeps everything, reports the orphan and issues no DELETE", func() {
		rec := &deleteRecorder{}
		h := newHarness()
		h.r.Client = recordingClient(rec)
		h.fake.Cluster = h.r.Client

		cpu, mem := resource.MustParse("4"), resource.MustParse("8Gi")
		createPlatform(func(cr *platformv1alpha1.KServePlatform) {
			cr.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{
				{Name: "ac5-team-a", Quota: &platformv1alpha1.NamespaceQuota{CPU: &cpu, Memory: &mem}},
				{Name: ac5TeamB, Quota: &platformv1alpha1.NamespaceQuota{CPU: &cpu}},
			}
		})
		h.installAndReady()
		Expect(getPlatform().Status.OrphanedNamespaces).To(BeEmpty())

		for _, name := range []string{"ac5-team-a", ac5TeamB} {
			ns := &corev1.Namespace{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, ns)).To(Succeed())
			Expect(ns.Labels).To(HaveKeyWithValue(BootstrappedByLabel, SingletonName))
			Expect(ns.OwnerReferences).To(BeEmpty())
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "workload", Namespace: ac5TeamB},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "example.invalid/c:test"}}},
		}
		Expect(k8sClient.Create(ctx, pod)).To(Succeed())

		cr := getPlatform()
		cr.Spec.Namespaces = cr.Spec.Namespaces[:1]
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		h.reconcile()

		Expect(getPlatform().Status.OrphanedNamespaces).To(ConsistOf(ac5TeamB))
		b := func(name string) types.NamespacedName {
			return types.NamespacedName{Namespace: ac5TeamB, Name: name}
		}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ac5TeamB}, &corev1.Namespace{})).To(Succeed())
		Expect(k8sClient.Get(ctx, b(quotaName), &corev1.ResourceQuota{})).To(Succeed())
		Expect(k8sClient.Get(ctx, b(limitRangeName), &corev1.LimitRange{})).To(Succeed())
		Expect(k8sClient.Get(ctx, b(networkPolicy), &networkingv1.NetworkPolicy{})).To(Succeed())
		Expect(k8sClient.Get(ctx, b(teamEditRole), &rbacv1.RoleBinding{})).To(Succeed())
		Expect(k8sClient.Get(ctx, b("workload"), &corev1.Pod{})).To(Succeed())
		Expect(rec.count()).To(BeZero(), "recorded DELETE calls: %v", rec.calls)
	})

	It("[AC5] does not bootstrap the operator or KServe namespaces and reports them as rejected", func() {
		h := newHarness()
		ensureNamespace(testOperatorNS)
		createPlatform(func(cr *platformv1alpha1.KServePlatform) {
			cr.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: testOperatorNS}, {Name: testKServeNS}, {Name: "ac5-fine"}}
		})
		h.installAndReady()
		h.events()
		h.reconcile()

		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionReady, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)
		expectCond(cr, platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonNamespaceRejected)
		Expect(cond(cr, platformv1alpha1.ConditionDegraded).Message).To(And(ContainSubstring(testOperatorNS), ContainSubstring(testKServeNS)))
		for _, name := range []string{testOperatorNS, testKServeNS} {
			ns := &corev1.Namespace{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, ns)).To(Succeed())
			Expect(ns.Labels).NotTo(HaveKey(BootstrappedByLabel))
			Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: name, Name: limitRangeName}, &corev1.LimitRange{})).NotTo(Succeed())
		}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: "ac5-fine", Name: limitRangeName}, &corev1.LimitRange{})).To(Succeed())
	})

	It("[AC5] refuses to adopt a pre-existing Namespace that lacks the bootstrapped-by label", func() {
		h := newHarness()
		ensureNamespace(ac5Existing)
		createPlatform(func(cr *platformv1alpha1.KServePlatform) {
			cr.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: ac5Existing}}
		})
		h.installAndReady()

		cr := getPlatform()
		expectCond(cr, platformv1alpha1.ConditionDegraded, metav1.ConditionTrue, platformv1alpha1.ReasonNamespaceRejected)
		Expect(cond(cr, platformv1alpha1.ConditionDegraded).Message).To(ContainSubstring(ac5Existing))
		Expect(hasEvent(h.events(), platformv1alpha1.ReasonNamespaceRejected)).To(BeTrue())
		ns := &corev1.Namespace{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ac5Existing}, ns)).To(Succeed())
		Expect(ns.Labels).NotTo(HaveKey(BootstrappedByLabel))
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ac5Existing, Name: limitRangeName}, &corev1.LimitRange{})).NotTo(Succeed())

		// Once the namespace is labelled by an admin it is bootstrapped and the condition clears.
		ns.Labels = map[string]string{BootstrappedByLabel: SingletonName}
		Expect(k8sClient.Update(ctx, ns)).To(Succeed())
		h.reconcile()
		expectCond(getPlatform(), platformv1alpha1.ConditionDegraded, metav1.ConditionFalse, platformv1alpha1.ReasonReconciled)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ac5Existing, Name: limitRangeName}, &corev1.LimitRange{})).To(Succeed())
	})

	It("[AC5] adds a GPU quota entry only when gpu.enabled is set", func() {
		h := newHarness()
		gpu := resource.MustParse("2")
		createPlatform(func(cr *platformv1alpha1.KServePlatform) {
			cr.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: "ac5-gpu", Quota: &platformv1alpha1.NamespaceQuota{GPU: &gpu}}}
			cr.Spec.GPU = platformv1alpha1.GPUSpec{Enabled: true}
		})
		h.installAndReady()
		rq := &corev1.ResourceQuota{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: "ac5-gpu", Name: quotaName}, rq)).To(Succeed())
		Expect(rq.Spec.Hard).To(HaveKey(corev1.ResourceName("requests.nvidia.com/gpu")))
	})
})
