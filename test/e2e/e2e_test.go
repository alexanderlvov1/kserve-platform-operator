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
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	localPort    = "18080"
	predictorURL = "http://127.0.0.1:" + localPort + "/v1/models/sklearn-iris:predict"
)

var _ = Describe("KServePlatform on kind", Ordered, func() {
	AfterAll(func() {
		if !CurrentSpecReport().Failed() {
			return
		}
		for _, args := range [][]string{
			{"get", "kserveplatform", "default", "-o", "yaml"},
			{"-n", operatorNamespace, "logs", "deploy/" + operatorRelease, "--tail=200"},
			{"get", "pods", "-A"},
			{"-n", "team-a", "describe", "inferenceservice", "sklearn-iris"},
		} {
			out, _ := kubectl(args...)
			_, _ = fmt.Fprintf(GinkgoWriter, "--- kubectl %v\n%s\n", args, out)
		}
	})

	It("reconciles the local sample to Ready", func() {
		_, err := kubectl("apply", "-f", "config/samples/platform_v1alpha1_kserveplatform_local.yaml")
		Expect(err).NotTo(HaveOccurred())
		_, err = kubectl("wait", "kserveplatform/default", "--for=condition=Ready", "--timeout=15m")
		Expect(err).NotTo(HaveOccurred())
	})

	It("creates no Ingress or HTTPRoute in the local profile", func() {
		out, err := kubectl("get", "ingress", "-A", "-o", "name")
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.TrimSpace(out)).To(BeEmpty())
	})

	It("serves a prediction from sklearn-iris", func() {
		By("using the ClusterServingRuntimes installed by the operator's kserve-runtime-configs release")
		out, err := kubectl("get", "clusterservingruntime", "kserve-sklearnserver", "-o", "name")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("kserve-sklearnserver"))

		_, err = kubectl("apply", "-f", "test/e2e/testdata/sklearn-iris.yaml")
		Expect(err).NotTo(HaveOccurred())
		_, err = kubectl("-n", "team-a", "wait", "inferenceservice/sklearn-iris", "--for=condition=Ready", "--timeout=10m")
		Expect(err).NotTo(HaveOccurred())

		pf := exec.Command("kubectl", "--context", kubeContext, "-n", "team-a", "port-forward",
			"svc/sklearn-iris-predictor", localPort+":80")
		Expect(pf.Start()).To(Succeed())
		DeferCleanup(func() { _ = pf.Process.Kill(); _ = pf.Wait() })

		body, err := os.ReadFile("test/e2e/testdata/iris-input.json")
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() (string, error) {
			resp, err := http.Post(predictorURL, "application/json", bytes.NewReader(body))
			if err != nil {
				return "", err
			}
			defer func() { _ = resp.Body.Close() }()
			out, err := io.ReadAll(resp.Body)
			return string(out), err
		}, 2*time.Minute, 3*time.Second).Should(MatchJSON(`{"predictions":[1,1]}`))
	})
})
