//go:build e2e
// +build e2e

// Package gpu holds the vendor-parameterised GPU e2e specs. Two labels select what runs:
//
//	fake: advertises GPU_RESOURCE on a kind node and runs a pause pod. NOT hardware verification.
//	real: runs a vendor tool on a real GPU in the CURRENT kubectl context, or skips.
package gpu

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kserve-platform/kserve-platform-operator/test/utils"
)

const (
	managerImage      = "kserve-platform-operator:e2e"
	operatorNamespace = "kserve-platform-system"
	operatorRelease   = "kserve-platform-operator"
	gpuNamespace      = "gpu-team"
	nvidiaGPU         = "nvidia.com/gpu"
	amdGPU            = "amd.com/gpu"
)

func TestGPUE2E(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "gpu e2e suite")
}

// gpuResource is the extended resource under test (env GPU_RESOURCE).
func gpuResource(def string) string {
	if v := os.Getenv("GPU_RESOURCE"); v != "" {
		return v
	}
	return def
}

func kindCluster() string {
	if v := os.Getenv("KIND_CLUSTER"); v != "" {
		return v
	}
	return "kserve-platform-e2e"
}

// kubectlIn runs kubectl against kubeContext, or against the current context when it is empty.
func kubectlIn(kubeContext string, args ...string) (string, error) {
	if kubeContext != "" {
		args = append([]string{"--context", kubeContext}, args...)
	}
	return utils.Run(exec.Command("kubectl", args...))
}

// platformManifest is a KServePlatform that bootstraps gpuNamespace with a GPU quota of 2 and
// the given resource name.
func platformManifest(resource string) string {
	return fmt.Sprintf(`apiVersion: platform.kserveplatform.io/v1alpha1
kind: KServePlatform
metadata:
  name: default
spec:
  version: v0.21.0
  profile: local
  deploymentMode: RawDeployment
  gpu:
    enabled: true
    resourceName: %s
  namespaces:
    - name: %s
      quota:
        cpu: "4"
        memory: 8Gi
        gpu: "2"
`, resource, gpuNamespace)
}

// gpuPod is a pod that requests one unit of resource and runs image with the shell command cmd.
func gpuPod(name, resource, image, cmd string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: %s
  namespace: %s
spec:
  restartPolicy: Never
  containers:
    - name: gpu
      image: %s
      command: ["sh", "-c", %q]
      resources:
        requests:
          cpu: 10m
          memory: 16Mi
          %s: "1"
        limits:
          %s: "1"
`, name, gpuNamespace, image, cmd, resource, resource)
}

// applyYAML applies a manifest on stdin.
func applyYAML(kubeContext, manifest string) {
	args := []string{"apply", "-f", "-"}
	if kubeContext != "" {
		args = append([]string{"--context", kubeContext}, args...)
	}
	cmd := exec.Command("kubectl", args...)
	cmd.Stdin = strings.NewReader(manifest)
	_, err := utils.Run(cmd)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
}

// installOperator installs cert-manager (test fixture) and the operator chart. kind loads the
// locally built image into the kind cluster; it is false for an arbitrary real cluster, where the
// image named by OPERATOR_IMAGE (default kserve-platform-operator:e2e) must already be available.
func installOperator(kubeContext string, kind bool) {
	image := managerImage
	if v := os.Getenv("OPERATOR_IMAGE"); v != "" {
		image = v
	}
	repo, tag, _ := strings.Cut(image, ":")
	if kind {
		By("building the manager image and loading it on kind")
		_, err := utils.Run(exec.Command("make", "docker-build", "IMG="+managerImage))
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, os.Setenv("KIND_CLUSTER", kindCluster())).To(Succeed())
		ExpectWithOffset(1, utils.LoadImageToKindClusterWithName(managerImage)).To(Succeed())
	}
	By("installing cert-manager (test fixture)")
	ExpectWithOffset(1, os.Setenv("KUBE_CONTEXT", kubeContext)).To(Succeed())
	_, err := utils.Run(exec.Command("bash", "hack/install-test-prereqs.sh"))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())

	By("installing the operator chart")
	args := []string{"upgrade", "--install", operatorRelease, "charts/kserve-platform-operator",
		"--namespace", operatorNamespace, "--create-namespace",
		"--set", "image.repository=" + repo, "--set", "image.tag=" + tag,
		"--wait", "--timeout", "5m"}
	if kubeContext != "" {
		args = append([]string{"--kube-context", kubeContext}, args...)
	}
	_, err = utils.Run(exec.Command("helm", args...))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
}

// expectGPUPrerequisite asserts the GPUCapacityAdvertised prerequisite's satisfied value.
func expectGPUPrerequisite(kubeContext, want string) {
	out, err := kubectlIn(kubeContext, "get", "kserveplatform", "default", "-o",
		`jsonpath={.status.prerequisites[?(@.name=="GPUCapacityAdvertised")].satisfied}`)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, strings.TrimSpace(out)).To(Equal(want), "GPUCapacityAdvertised.satisfied")
}

// waitPlatformReady waits for the KServePlatform to be Ready.
func waitPlatformReady(kubeContext string) {
	_, err := kubectlIn(kubeContext, "wait", "kserveplatform/default", "--for=condition=Ready", "--timeout=15m")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
}

var eventually = func(f func() (string, error)) AsyncAssertion {
	return Eventually(f, 3*time.Minute, 3*time.Second)
}
