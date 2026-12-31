//go:build e2e
// +build e2e

package gpu

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/resource"
)

// defaultNvidiaImage ships (or gets injected with) nvidia-smi by the NVIDIA container toolkit. It is
// a CUDA base image of roughly a hundred to a few hundred MB; no model is downloaded.
const defaultNvidiaImage = "nvidia/cuda:12.4.1-base-ubuntu22.04"

// nodesAdvertising returns the nodes of the CURRENT kubectl context whose allocatable for res is > 0.
func nodesAdvertising(res string) ([]string, error) {
	out, err := kubectlIn("", "get", "nodes", "-o", "json")
	if err != nil {
		return nil, err
	}
	var list struct {
		Items []struct {
			Metadata struct{ Name string } `json:"metadata"`
			Status   struct {
				Allocatable map[string]string `json:"allocatable"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, err
	}
	var names []string
	for _, n := range list.Items {
		if q, err := resource.ParseQuantity(n.Status.Allocatable[res]); err == nil && !q.IsZero() {
			names = append(names, n.Metadata.Name)
		}
	}
	return names, nil
}

// verifyCommand and testImage resolve the vendor-specific verification; ok is false when the user
// must set GPU_VERIFY_CMD / GPU_TEST_IMAGE themselves.
func verifyCommand(res string) (string, bool) {
	if v := os.Getenv("GPU_VERIFY_CMD"); v != "" {
		return v, true
	}
	switch res {
	case nvidiaGPU:
		return "nvidia-smi -L", true
	case amdGPU:
		return "rocm-smi --showid", true
	}
	return "", false
}

func testImage(res string) (string, bool) {
	if v := os.Getenv("GPU_TEST_IMAGE"); v != "" {
		return v, true
	}
	if res == nvidiaGPU {
		return defaultNvidiaImage, true
	}
	return "", false
}

// REAL GPU path. It uses the CURRENT kubectl context, never creates a cluster, and SKIPS (exit 0,
// visible SKIP) unless a node reports allocatable > 0 for GPU_RESOURCE. A pass here means the vendor
// tool ran inside a pod that was granted the GPU; it says nothing about serving runtimes.
var _ = Describe("GPU on a real cluster (current kubectl context)", Ordered, Label("real"), func() {
	res := gpuResource(nvidiaGPU)
	var createdPlatform bool

	BeforeAll(func() {
		nodes, err := nodesAdvertising(res)
		if err != nil {
			_, _ = fmt.Fprintf(GinkgoWriter, "kubectl get nodes: %v\n", err)
			skip := "SKIP: cannot reach a cluster through the current kubectl context; no GPU verification was performed"
			fmt.Println(skip)
			Skip(skip)
		}
		if len(nodes) == 0 {
			skip := fmt.Sprintf("SKIP: no node in the current kubectl context reports allocatable %s > 0; no GPU verification was performed", res)
			fmt.Println(skip)
			Skip(skip)
		}
		_, _ = fmt.Fprintf(GinkgoWriter, "nodes advertising %s: %v\n", res, nodes)

		_, ok := verifyCommand(res)
		Expect(ok).To(BeTrue(), "set GPU_VERIFY_CMD: no default verification command for %s", res)
		_, ok = testImage(res)
		Expect(ok).To(BeTrue(), "set GPU_TEST_IMAGE: no default image carrying the vendor tool for %s", res)

		// An existing Deployment is not enough: it may never have become Available (for example the
		// image was not loaded into the cluster). Install only when it does not exist at all.
		if _, err := kubectlIn("", "-n", operatorNamespace, "get", "deploy", operatorRelease); err != nil {
			installOperator("", false)
		}
		image := managerImage
		if v := os.Getenv("OPERATOR_IMAGE"); v != "" {
			image = v
		}
		_, err = kubectlIn("", "-n", operatorNamespace, "rollout", "status", "deploy/"+operatorRelease, "--timeout=2m")
		Expect(err).NotTo(HaveOccurred(),
			"the operator Deployment did not become Available within 2m. If its pod shows ErrImagePull or ImagePullBackOff, "+
				"the image %q is not available to the cluster: build and load it, for example "+
				"`make docker-build IMG=%s && minikube image load %s`, then `kubectl -n %s rollout restart deploy/%s`",
			image, image, image, operatorNamespace, operatorRelease)
		if _, err := kubectlIn("", "get", "kserveplatform", "default"); err != nil {
			createdPlatform = true
		}
	})

	AfterAll(func() {
		_, _ = kubectlIn("", "-n", gpuNamespace, "delete", "pod", "gpu-real", "--ignore-not-found", "--wait=false")
		if createdPlatform {
			_, _ = kubectlIn("", "delete", "kserveplatform", "default", "--ignore-not-found", "--timeout=10m")
			_, _ = kubectlIn("", "delete", "namespace", gpuNamespace, "--ignore-not-found", "--wait=false")
		}
	})

	It("configures gpu.resourceName and reports the resource advertised", func() {
		applyYAML("", platformManifest(res))
		waitPlatformReady("")
		expectGPUPrerequisite("", "true")
	})

	It("runs the vendor verification command in a pod that requested 1 GPU", func() {
		cmd, _ := verifyCommand(res)
		image, _ := testImage(res)
		applyYAML("", gpuPod("gpu-real", res, image, cmd))
		Eventually(func() (string, error) {
			return kubectlIn("", "-n", gpuNamespace, "get", "pod", "gpu-real", "-o", "jsonpath={.status.phase}")
		}, 15*time.Minute, 5*time.Second).Should(Or(Equal("Succeeded"), Equal("Failed")))

		logs, _ := kubectlIn("", "-n", gpuNamespace, "logs", "gpu-real")
		_, _ = fmt.Fprintf(GinkgoWriter, "--- %s output:\n%s\n", cmd, logs)
		phase, err := kubectlIn("", "-n", gpuNamespace, "get", "pod", "gpu-real", "-o", "jsonpath={.status.phase}")
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.TrimSpace(phase)).To(Equal("Succeeded"), "%s failed:\n%s", cmd, logs)
		Expect(strings.TrimSpace(logs)).NotTo(BeEmpty(), "%s printed nothing", cmd)
	})
})
