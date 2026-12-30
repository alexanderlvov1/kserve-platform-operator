//go:build e2e
// +build e2e

package gpu

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// These specs FAKE a GPU: they patch a kind node's status to advertise GPU_RESOURCE and schedule a
// pause pod that requests it. They prove the operator's quota/capacity wiring and the scheduler's
// extended-resource accounting for a vendor resource name. They are NOT hardware verification: no
// driver, device plugin, runtime or GPU is involved.
var _ = Describe("GPU wiring with a FAKE advertised resource (NOT hardware verification)", Ordered, Label("fake"), func() {
	kubeContext := "kind-" + kindCluster()
	resource := gpuResource(amdGPU)
	var node string

	// jsonPointer escapes the "/" of an extended resource name for a JSON patch path.
	jsonPointer := func(s string) string { return strings.ReplaceAll(s, "/", "~1") }

	BeforeAll(func() {
		By("FAKE GPU path: advertising " + resource + " on a kind node; this is not hardware verification")
		installOperator(kubeContext, true)

		out, err := kubectlIn(kubeContext, "get", "nodes", "-o", "jsonpath={.items[0].metadata.name}")
		Expect(err).NotTo(HaveOccurred())
		node = strings.TrimSpace(out)
		Expect(node).NotTo(BeEmpty())
		patch := fmt.Sprintf(`{"status":{"capacity":{%q:"1"},"allocatable":{%q:"1"}}}`, resource, resource)
		_, err = kubectlIn(kubeContext, "patch", "node", node, "--subresource=status", "--type=merge", "-p", patch)
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		_, _ = kubectlIn(kubeContext, "-n", gpuNamespace, "delete", "pod", "gpu-fake-1", "gpu-fake-2", "--ignore-not-found", "--wait=false")
		if node != "" {
			remove := fmt.Sprintf(`[{"op":"remove","path":"/status/capacity/%s"},{"op":"remove","path":"/status/allocatable/%s"}]`,
				jsonPointer(resource), jsonPointer(resource))
			_, _ = kubectlIn(kubeContext, "patch", "node", node, "--subresource=status", "--type=json", "-p", remove)
		}
		_, _ = kubectlIn(kubeContext, "delete", "kserveplatform", "default", "--ignore-not-found", "--timeout=10m")
	})

	It("reconciles a platform with gpu.resourceName set to the fake resource and reports it advertised", func() {
		applyYAML(kubeContext, platformManifest(resource))
		waitPlatformReady(kubeContext)
		expectGPUPrerequisite(kubeContext, "true")
	})

	It("bootstraps a team namespace whose ResourceQuota is keyed by the configured resource", func() {
		out, err := kubectlIn(kubeContext, "-n", gpuNamespace, "get", "resourcequota", "-o", "json")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring(`"requests.` + resource + `": "2"`))
	})

	It("schedules a pod requesting 1 of the resource and accounts it in quota and on the node", func() {
		applyYAML(kubeContext, gpuPod("gpu-fake-1", resource, "registry.k8s.io/pause:3.10", "true"))
		eventually(func() (string, error) {
			return kubectlIn(kubeContext, "-n", gpuNamespace, "get", "pod", "gpu-fake-1", "-o", "jsonpath={.spec.nodeName}")
		}).Should(Equal(node), "pod scheduled to the node advertising the resource")

		usedPath := "{.items[0].status.used.requests\\." + strings.ReplaceAll(resource, ".", `\.`) + "}"
		eventually(func() (string, error) {
			return kubectlIn(kubeContext, "-n", gpuNamespace, "get", "resourcequota", "-o", "jsonpath="+usedPath)
		}).Should(Equal("1"), "quota used for the vendor resource")

		out, err := kubectlIn(kubeContext, "describe", "node", node)
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(MatchRegexp(`(?m)^\s+`+strings.ReplaceAll(resource, ".", `\.`)+`\s+1\s+1\s*$`),
			"node 'Allocated resources' shows 1 of 1 requested")
	})

	It("keeps a second pod Pending because the node's fake capacity of 1 is used up", func() {
		applyYAML(kubeContext, gpuPod("gpu-fake-2", resource, "registry.k8s.io/pause:3.10", "true"))
		eventually(func() (string, error) {
			return kubectlIn(kubeContext, "-n", gpuNamespace, "get", "events",
				"--field-selector", "involvedObject.name=gpu-fake-2,reason=FailedScheduling", "-o", "jsonpath={.items[*].message}")
		}).Should(ContainSubstring("Insufficient " + resource))
	})
})
