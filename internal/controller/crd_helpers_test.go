package controller

import (
	"encoding/json"
	"os"
	"path/filepath"

	. "github.com/onsi/gomega"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"

	"github.com/kserve-platform/kserve-platform-operator/internal/helm"
)

// testVersions is an injected supported-version list. It is deliberately not the production list:
// it contains v0.21.10 and v0.21.9, whose lexical order is the reverse of their semver order.
var testVersions = []string{"v0.21.0", "v0.21.9", "v0.21.10"}

var crdFile = filepath.Join("..", "..", "config", "crd", "bases", "platform.kserveplatform.io_kserveplatforms.yaml")

func readCRD() *apiextensionsv1.CustomResourceDefinition {
	data, err := os.ReadFile(crdFile)
	Expect(err).NotTo(HaveOccurred())
	crd := &apiextensionsv1.CustomResourceDefinition{}
	Expect(yaml.UnmarshalStrict(data, crd)).To(Succeed())
	return crd
}

func versionProp(crd *apiextensionsv1.CustomResourceDefinition) *apiextensionsv1.JSONSchemaProps {
	spec := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"]
	prop := spec.Properties["version"]
	return &prop
}

// loadCRDWithVersions returns the generated CRD with the spec.version enum and downgrade rule
// rebuilt from versions using the same helpers as hack/gen-version-enum.go.
func loadCRDWithVersions(versions []string) *apiextensionsv1.CustomResourceDefinition {
	crd := readCRD()
	spec := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"]
	prop := spec.Properties["version"]
	prop.Enum = nil
	for _, v := range helm.SortedVersions(versions) {
		raw, err := json.Marshal(v)
		Expect(err).NotTo(HaveOccurred())
		prop.Enum = append(prop.Enum, apiextensionsv1.JSON{Raw: raw})
	}
	Expect(prop.XValidations).To(HaveLen(1))
	prop.XValidations[0].Rule = helm.DowngradeRuleCEL(versions)
	spec.Properties["version"] = prop
	crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"] = spec
	return crd
}
