package controller

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
)

func getServiceMonitor() (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(serviceMonitorGVK)
	err := k8sClient.Get(ctx, types.NamespacedName{Namespace: testKServeNS, Name: serviceMonitorName}, u)
	return u, err
}

func getDashboard() (*corev1.ConfigMap, error) {
	cm := &corev1.ConfigMap{}
	err := k8sClient.Get(ctx, types.NamespacedName{Namespace: testKServeNS, Name: dashboardName}, cm)
	return cm, err
}

var _ = Describe("Observability [AC10]", func() {
	BeforeEach(func() {
		resetCluster()
		ensureNamespace(testKServeNS)
		installCertManagerFixture()
		createCRD("monitoring.coreos.com", "servicemonitors", "ServiceMonitor")
	})
	AfterEach(func() {
		_ = k8sClient.Delete(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: dashboardName, Namespace: testKServeNS}})
		resetCluster()
	})

	It("[AC10] applies a ServiceMonitor and a labelled Grafana dashboard ConfigMap, then removes both when disabled", func() {
		h := newHarness()
		createPlatform(func(cr *platformv1alpha1.KServePlatform) { cr.Spec.Observability.Enabled = true })
		h.reconcile()
		expectCond(getPlatform(), platformv1alpha1.ConditionObservabilityReady, metav1.ConditionFalse, platformv1alpha1.ReasonNotReady)
		_, err := getServiceMonitor()
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "nothing is applied before the release is ready")

		setAvailable(testKServeNS, true)
		h.reconcile()
		h.reconcile()
		expectCond(getPlatform(), platformv1alpha1.ConditionObservabilityReady, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)

		sm, err := getServiceMonitor()
		Expect(err).NotTo(HaveOccurred())
		Expect(sm.GetLabels()).To(HaveKeyWithValue(ManagedLabel, valueTrue))
		selector, _, _ := unstructured.NestedStringMap(sm.Object, "spec", "selector", "matchLabels")
		Expect(selector).To(HaveKeyWithValue("control-plane", "kserve-controller-manager"))
		endpoints, _, _ := unstructured.NestedSlice(sm.Object, "spec", "endpoints")
		Expect(endpoints).To(HaveLen(1))
		Expect(endpoints[0]).To(HaveKeyWithValue("port", "https"))

		cm, err := getDashboard()
		Expect(err).NotTo(HaveOccurred())
		Expect(cm.Labels).To(HaveKeyWithValue("grafana_dashboard", "1"))
		Expect(cm.Labels).To(HaveKeyWithValue(ManagedLabel, valueTrue))
		var dash map[string]any
		Expect(json.Unmarshal([]byte(cm.Data[dashboardKey]), &dash)).To(Succeed())
		Expect(dash).To(HaveKey("panels"))

		cr := getPlatform()
		cr.Spec.Observability.Enabled = false
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		h.reconcile()
		_, err = getServiceMonitor()
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
		_, err = getDashboard()
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
		expectCond(getPlatform(), platformv1alpha1.ConditionObservabilityReady, metav1.ConditionTrue, platformv1alpha1.ReasonDisabled)
	})

	It("[AC10] never deletes a same-named object that lacks the managed label", func() {
		h := newHarness()
		createPlatform(nil)
		h.installAndReady()
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: dashboardName, Namespace: testKServeNS}})).To(Succeed())

		h.reconcile()
		_, err := getDashboard()
		Expect(err).NotTo(HaveOccurred())
	})
})
