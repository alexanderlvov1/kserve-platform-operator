package controller

import (
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm/fake"
)

const (
	amdGPU            = "amd.com/gpu"
	webhookName       = "webhook"
	teamA             = "team-a"
	teamB             = "team-b"
	ac5TeamB          = "ac5-team-b"
	ac5Existing       = "ac5-existing"
	testKServeNS      = "kserve-test"
	testCertManagerNS = "cert-manager"
	testOperatorNS    = "kserve-platform-test-system"
)

const resourcesManifest = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: kserve-controller-manager
  namespace: kserve-test
  labels:
    platform.kserveplatform.io/managed: "true"
spec:
  selector:
    matchLabels: {app: kserve}
  template:
    metadata:
      labels: {app: kserve}
    spec:
      containers:
      - name: manager
        image: example.invalid/kserve:test
`

// runtimeManifest stands in for the ClusterServingRuntimes of kserve-runtime-configs.
const runtimeManifest = `apiVersion: v1
kind: ConfigMap
metadata:
  name: kserve-runtime-fixture
  namespace: kserve-test
  labels:
    platform.kserveplatform.io/managed: "true"
data:
  runtime: sklearn
`

// testClock is the injected reconciler clock.
type testClock struct{ t time.Time }

func (c *testClock) Now() time.Time          { return c.t }
func (c *testClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

type harness struct {
	r     *KServePlatformReconciler
	fake  *fake.Fake
	clock *testClock
	rec   *record.FakeRecorder
}

// newHarness builds a reconciler over a fake Helm client whose releases are applied to envtest.
// Versions are the injected test list; chart values are translated as for v0.21.0.
func newHarness() *harness {
	f := fake.New()
	f.Cluster = k8sClient
	f.Manifests[helm.ChartResources] = resourcesManifest
	f.Manifests[helm.ChartRuntimeConfigs] = runtimeManifest
	clock := &testClock{t: time.Now()}
	rec := record.NewFakeRecorder(100)
	return &harness{
		fake: f, clock: clock, rec: rec,
		r: &KServePlatformReconciler{
			Client: k8sClient, Scheme: k8sClient.Scheme(), Reader: k8sClient, Recorder: rec, Helm: f,
			KServeNamespace: testKServeNS, OperatorNamespace: testOperatorNS, CertManagerNamespace: testCertManagerNS,
			ReadinessTimeout: 10 * time.Minute,
			Versions:         testVersions,
			Values: func(in helm.ValuesInput) (map[string]any, error) {
				in.Version = "v0.21.0"
				return helm.ResourcesValues(in)
			},
			Now: clock.Now,
		},
	}
}

func (h *harness) reconcile() ctrl.Result {
	res, err := h.r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: SingletonName}})
	Expect(err).NotTo(HaveOccurred())
	return res
}

func (h *harness) events() []string {
	var out []string
	for {
		select {
		case e := <-h.rec.Events:
			out = append(out, e)
		default:
			return out
		}
	}
}

func getPlatform() *platformv1alpha1.KServePlatform {
	cr := &platformv1alpha1.KServePlatform{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Name: SingletonName}, cr)).To(Succeed())
	return cr
}

func cond(cr *platformv1alpha1.KServePlatform, t string) metav1.Condition {
	for _, c := range cr.Status.Conditions {
		if c.Type == t {
			return c
		}
	}
	Fail("condition " + t + " not present")
	return metav1.Condition{}
}

func expectCond(cr *platformv1alpha1.KServePlatform, t string, status metav1.ConditionStatus, reason string) {
	c := cond(cr, t)
	ExpectWithOffset(1, c.Status).To(Equal(status), "condition %s: %s", t, c.Message)
	ExpectWithOffset(1, c.Reason).To(Equal(reason), "condition %s: %s", t, c.Message)
}

func createPlatform(mutate func(*platformv1alpha1.KServePlatform)) {
	cr := newPlatform(SingletonName, "v0.21.0")
	if mutate != nil {
		mutate(cr)
	}
	Expect(k8sClient.Create(ctx, cr)).To(Succeed())
}

func setVersion(v string) {
	cr := getPlatform()
	cr.Spec.Version = platformv1alpha1.KServeVersion(v)
	Expect(k8sClient.Update(ctx, cr)).To(Succeed())
}

func ensureNamespace(name string) {
	err := k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
	if err != nil {
		Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
	}
}

func fixtureCRD(group, plural, kind string) *apiextensionsv1.CustomResourceDefinition {
	preserve := true
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: plural + "." + group},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: group,
			Names: apiextensionsv1.CustomResourceDefinitionNames{Plural: plural, Kind: kind},
			Scope: apiextensionsv1.NamespaceScoped,
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{
				Name: "v1", Served: true, Storage: true,
				Schema: &apiextensionsv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
					Type: "object", XPreserveUnknownFields: &preserve,
				}},
			}},
		},
	}
}

func createCRD(group, plural, kind string) {
	err := k8sClient.Create(ctx, fixtureCRD(group, plural, kind))
	if err != nil {
		Expect(apierrors.IsAlreadyExists(err)).To(BeTrue(), "%v", err)
	}
}

func deleteCRD(plural, group string) {
	err := k8sClient.Delete(ctx, &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: plural + "." + group}})
	if err != nil {
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	}
}

// setAvailable writes Deployment .status, since envtest runs no deployment controller.
func setAvailable(namespace string, available bool) {
	list := &appsv1.DeploymentList{}
	Expect(k8sClient.List(ctx, list, client.InNamespace(namespace))).To(Succeed())
	status := corev1.ConditionFalse
	if available {
		status = corev1.ConditionTrue
	}
	for i := range list.Items {
		d := &list.Items[i]
		d.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: status}}
		Expect(k8sClient.Status().Update(ctx, d)).To(Succeed())
	}
}

// installCertManagerFixture creates the cert-manager CRD and an Available webhook Deployment.
func installCertManagerFixture() {
	createCRD("cert-manager.io", "certificates", "Certificate")
	ensureNamespace(testCertManagerNS)
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "cert-manager-webhook", Namespace: testCertManagerNS},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": webhookName}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": webhookName}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: webhookName, Image: "example.invalid/webhook:test"}}},
			},
		},
	}
	err := k8sClient.Create(ctx, d)
	if err != nil {
		Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
	}
	setAvailable(testCertManagerNS, true)
}

// resetCluster removes everything a spec may have created. Namespaces stay: envtest has no
// namespace controller, so they can never finish deleting.
func resetCluster() {
	// The reconciler adds a finalizer and no controller runs here to clear it.
	if cr := (&platformv1alpha1.KServePlatform{}); k8sClient.Get(ctx, types.NamespacedName{Name: SingletonName}, cr) == nil {
		cr.Finalizers = nil
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
	}
	err := k8sClient.Delete(ctx, newPlatform(SingletonName, "v0.21.0"))
	if err != nil {
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	}
	// Bootstrapped namespaces outlive specs; unlabel them so they are not reported as orphans.
	nsList := &corev1.NamespaceList{}
	Expect(k8sClient.List(ctx, nsList, client.MatchingLabels{BootstrappedByLabel: SingletonName})).To(Succeed())
	for i := range nsList.Items {
		ns := &nsList.Items[i]
		delete(ns.Labels, BootstrappedByLabel)
		Expect(k8sClient.Update(ctx, ns)).To(Succeed())
	}
	for _, ns := range []string{testKServeNS, testCertManagerNS} {
		Expect(k8sClient.DeleteAllOf(ctx, &appsv1.Deployment{}, client.InNamespace(ns))).To(Succeed())
	}
	for _, c := range [][2]string{
		{"certificates", "cert-manager.io"}, {"services", "serving.knative.dev"},
		{"servicemonitors", "monitoring.coreos.com"}, {"gateways", "gateway.networking.k8s.io"},
		{"gateways", "networking.istio.io"}, {"inferenceservices", "serving.kserve.io"}, {"trainedmodels", "serving.kserve.io"},
	} {
		deleteCRD(c[0], c[1])
	}
	Eventually(func() int {
		list := &apiextensionsv1.CustomResourceDefinitionList{}
		Expect(k8sClient.List(ctx, list)).To(Succeed())
		n := 0
		for _, c := range list.Items {
			if !strings.HasSuffix(c.Name, ".platform.kserveplatform.io") {
				n++
			}
		}
		return n
	}).Should(BeZero())
}

func managedObjects() int {
	list := &appsv1.DeploymentList{}
	Expect(k8sClient.List(ctx, list, client.MatchingLabels{ManagedLabel: valueTrue})).To(Succeed())
	return len(list.Items)
}

// installAndReady drives a fresh platform to Ready=True at the current spec version: the charts,
// then readiness (which installs kserve-runtime-configs), then Ready.
func (h *harness) installAndReady() {
	h.reconcile()
	setAvailable(testKServeNS, true)
	h.reconcile()
	h.reconcile()
	expectCond(getPlatform(), platformv1alpha1.ConditionReady, metav1.ConditionTrue, platformv1alpha1.ReasonReconciled)
}

func reconcileRequest() ctrl.Request {
	return ctrl.Request{NamespacedName: types.NamespacedName{Name: SingletonName}}
}

// vendorGPUResources are the extended resource names the GPU specs run for.
var vendorGPUResources = []string{defaultGPUQuota, amdGPU, "gpu.intel.com/i915"}
