//go:build e2e
// +build e2e

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kserve-platform/kserve-platform-operator/test/utils"
)

const (
	managerImage      = "kserve-platform-operator:e2e"
	operatorNamespace = "kserve-platform-system"
	operatorRelease   = "kserve-platform-operator"
)

// kubeContext pins every kubectl/helm call to the dedicated kind cluster so a
// developer's other contexts are never touched.
var kubeContext = "kind-" + clusterName()

func clusterName() string {
	if v := os.Getenv("KIND_CLUSTER"); v != "" {
		return v
	}
	return "kserve-platform-e2e"
}

// kubectl runs kubectl against the e2e cluster and returns combined output.
func kubectl(args ...string) (string, error) {
	return utils.Run(exec.Command("kubectl", append([]string{"--context", kubeContext}, args...)...))
}

// TestE2E runs the kind smoke test (plan AC 9). The cluster must already exist
// (make kind-up); `make test-e2e` creates and deletes it.
func TestE2E(t *testing.T) {
	RegisterFailHandler(Fail)
	_, _ = fmt.Fprintf(GinkgoWriter, "Starting kserve-platform-operator e2e test suite\n")
	RunSpecs(t, "e2e suite")
}

var _ = BeforeSuite(func() {
	ExpectWithOffset(1, os.Setenv("KUBE_CONTEXT", kubeContext)).To(Succeed()) // used by hack/install-test-*.sh

	By("building the manager image")
	_, err := utils.Run(exec.Command("make", "docker-build", "IMG="+managerImage))
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "Failed to build the manager image")

	By("loading the manager image on kind")
	ExpectWithOffset(1, os.Setenv("KIND_CLUSTER", clusterName())).To(Succeed())
	ExpectWithOffset(1, utils.LoadImageToKindClusterWithName(managerImage)).To(Succeed())

	By("installing cert-manager (test fixture)")
	_, err = utils.Run(exec.Command("bash", "hack/install-test-prereqs.sh"))
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "Failed to install cert-manager")

	By("installing the operator chart")
	_, err = utils.Run(exec.Command("helm", "--kube-context", kubeContext, "upgrade", "--install",
		operatorRelease, "charts/kserve-platform-operator",
		"--namespace", operatorNamespace, "--create-namespace",
		"--set", "image.repository=kserve-platform-operator", "--set", "image.tag=e2e",
		"--wait", "--timeout", "5m"))
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "Failed to install the operator chart")
})

var _ = AfterSuite(func() {
	if CurrentSpecReport().Failed() || os.Getenv("E2E_KEEP") == "true" {
		return
	}
	By("removing the test InferenceService and platform")
	_, _ = kubectl("delete", "-f", "test/e2e/testdata/sklearn-iris.yaml", "--ignore-not-found", "--timeout=5m")
	_, _ = kubectl("delete", "kserveplatform", "default", "--ignore-not-found", "--timeout=10m")
})
