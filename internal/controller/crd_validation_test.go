package controller

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	platformv1alpha1 "github.com/kserve-platform/kserve-platform-operator/api/v1alpha1"
	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
)

func newPlatform(name, version string) *platformv1alpha1.KServePlatform {
	return &platformv1alpha1.KServePlatform{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       platformv1alpha1.KServePlatformSpec{Version: platformv1alpha1.KServeVersion(version)},
	}
}

var _ = Describe("KServePlatform CRD validation [AC1]", func() {
	AfterEach(func() {
		err := k8sClient.Delete(ctx, newPlatform("default", "v0.21.0"))
		if err != nil {
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		}
	})

	It("[AC1] is cluster-scoped, and its generated enum and downgrade rule match SupportedVersions", func() {
		crd := readCRD()
		Expect(string(crd.Spec.Scope)).To(Equal("Cluster"))

		prop := versionProp(crd)
		enum := make([]string, 0, len(prop.Enum))
		for _, raw := range prop.Enum {
			var v string
			Expect(json.Unmarshal(raw.Raw, &v)).To(Succeed())
			enum = append(enum, v)
		}
		Expect(enum).To(Equal(helm.SortedVersions(helm.SupportedVersions)))
		Expect(prop.XValidations).To(HaveLen(1))
		Expect(prop.XValidations[0].Rule).To(Equal(helm.DowngradeRuleCEL(helm.SupportedVersions)))
	})

	It("[AC1] accepts a valid object and applies defaults", func() {
		p := newPlatform("default", "v0.21.0")
		p.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: teamA}, {Name: teamB}}
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		Expect(p.Spec.Profile).To(Equal(platformv1alpha1.ProfileLocal))
		Expect(p.Spec.DeploymentMode).To(Equal(platformv1alpha1.DeploymentModeRaw))
	})

	It("[AC1] rejects an invalid profile", func() {
		p := newPlatform("default", "v0.21.0")
		p.Spec.Profile = "staging"
		Expect(k8sClient.Create(ctx, p)).To(MatchError(ContainSubstring("profile")))
	})

	It("[AC1] rejects an invalid deploymentMode", func() {
		p := newPlatform("default", "v0.21.0")
		p.Spec.DeploymentMode = "Knative"
		Expect(k8sClient.Create(ctx, p)).To(MatchError(ContainSubstring("deploymentMode")))
	})

	It("[AC1] accepts vendor extended resource names and rejects malformed or reserved ones", func() {
		for _, name := range vendorGPUResources {
			p := newPlatform("default", "v0.21.0")
			p.Spec.GPU = platformv1alpha1.GPUSpec{Enabled: true, ResourceName: name}
			Expect(k8sClient.Create(ctx, p)).To(Succeed(), name)
			Expect(k8sClient.Delete(ctx, p)).To(Succeed(), name)
		}
		for _, name := range []string{"gpu", "NVIDIA.com/gpu", "nvidia.com/", "/gpu", "nvidia.com/gpu/x", "nvidia.com/-gpu"} {
			p := newPlatform("default", "v0.21.0")
			p.Spec.GPU = platformv1alpha1.GPUSpec{Enabled: true, ResourceName: name}
			Expect(k8sClient.Create(ctx, p)).To(MatchError(ContainSubstring("resourceName")), name)
		}
		for _, name := range []string{"kubernetes.io/gpu", "foo.kubernetes.io/gpu"} {
			p := newPlatform("default", "v0.21.0")
			p.Spec.GPU = platformv1alpha1.GPUSpec{Enabled: true, ResourceName: name}
			Expect(k8sClient.Create(ctx, p)).To(MatchError(ContainSubstring("kubernetes.io namespace")), name)
		}
		p := newPlatform("default", "v0.21.0")
		p.Spec.GPU = platformv1alpha1.GPUSpec{Enabled: true, ResourceName: "requests.foo/gpu"}
		Expect(k8sClient.Create(ctx, p)).To(MatchError(ContainSubstring("requests.")))
	})

	It("[AC1] rejects an unsupported version", func() {
		Expect(k8sClient.Create(ctx, newPlatform("default", "v0.20.0"))).To(MatchError(ContainSubstring("version")))
	})

	It("[AC1] rejects a name other than default", func() {
		err := k8sClient.Create(ctx, newPlatform("other", "v0.21.0"))
		Expect(err).To(MatchError(ContainSubstring("must be named 'default'")))
	})

	It("[AC1] rejects duplicate namespaces[].name", func() {
		p := newPlatform("default", "v0.21.0")
		p.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: teamA}, {Name: teamA}}
		Expect(k8sClient.Create(ctx, p)).To(MatchError(ContainSubstring("Duplicate value")))
	})

	It("[AC1] rejects an invalid namespace name", func() {
		p := newPlatform("default", "v0.21.0")
		p.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: "Team_A"}}
		Expect(k8sClient.Create(ctx, p)).To(MatchError(ContainSubstring("namespaces")))
	})

	It("[AC5] rejects reserved namespace names kube-* and default", func() {
		for _, name := range []string{"kube-system", "kube-public", "default"} {
			p := newPlatform("default", "v0.21.0")
			p.Spec.Namespaces = []platformv1alpha1.NamespaceSpec{{Name: name}}
			Expect(k8sClient.Create(ctx, p)).To(MatchError(ContainSubstring("reserved namespace names")), name)
		}
	})

	It("[AC1] rejects a semver downgrade v0.21.10 -> v0.21.9 and accepts the upgrade v0.21.9 -> v0.21.10", func() {
		p := newPlatform("default", "v0.21.10")
		Expect(k8sClient.Create(ctx, p)).To(Succeed())

		p.Spec.Version = "v0.21.9"
		Expect(k8sClient.Update(ctx, p)).To(MatchError(ContainSubstring("must not be downgraded")))

		Expect(k8sClient.Delete(ctx, p)).To(Succeed())
		low := newPlatform("default", "v0.21.9")
		Expect(k8sClient.Create(ctx, low)).To(Succeed())
		low.Spec.Version = "v0.21.10"
		Expect(k8sClient.Update(ctx, low)).To(Succeed())
	})

	It("[AC1] allows an update that keeps the same version", func() {
		p := newPlatform("default", "v0.21.9")
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		p.Spec.Observability.Enabled = true
		Expect(k8sClient.Update(ctx, p)).To(Succeed())
	})
})
