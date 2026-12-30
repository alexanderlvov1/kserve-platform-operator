package helm

import (
	"bufio"
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/chart"
	chartv2 "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/engine"
	releasev1 "helm.sh/helm/v4/pkg/release/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

var (
	profiles = []string{ProfileLocal, ProfileEnterprise}
	modes    = []string{ModeRawDeployment, ModeServerless}
	bools    = []bool{false, true}
)

func controllerOf(t *testing.T, v map[string]any) map[string]any {
	t.Helper()
	return v["kserve"].(map[string]any)["controller"].(map[string]any)
}

const (
	testVersion   = "v0.21.0"
	knativeValue  = "Knative"
	standardValue = "Standard"
)

func TestResourcesValuesMatrix(t *testing.T) {
	for _, p := range profiles {
		for _, m := range modes {
			for _, gpu := range bools {
				for _, obs := range bools {
					name := fmt.Sprintf("%s/%s/gpu=%v/obs=%v", p, m, gpu, obs)
					t.Run(name, func(t *testing.T) {
						in := ValuesInput{Version: testVersion, Profile: p, DeploymentMode: m, GPU: gpu, Observability: obs}
						v, err := ResourcesValues(in)
						if err != nil {
							t.Fatal(err)
						}
						c := controllerOf(t, v)
						want := map[string]string{ModeRawDeployment: standardValue, ModeServerless: knativeValue}[m]
						if c["deploymentMode"] != want {
							t.Errorf("deploymentMode = %v, want %s", c["deploymentMode"], want)
						}
						gw := c["gateway"].(map[string]any)
						if gw["disableIngressCreation"] != (p == ProfileLocal) {
							t.Errorf("disableIngressCreation = %v for %s", gw["disableIngressCreation"], p)
						}
						_, gwAPI := gw["ingressGateway"]
						if gwAPI != (p == ProfileEnterprise && m == ModeRawDeployment) {
							t.Errorf("gateway api set = %v for %s/%s", gwAPI, p, m)
						}
						req := c["resources"].(map[string]any)["requests"].(map[string]any)
						wantCPU := map[string]string{ProfileLocal: "100m", ProfileEnterprise: "500m"}[p]
						if req["cpu"] != wantCPU {
							t.Errorf("cpu request = %v, want %s", req["cpu"], wantCPU)
						}
						// Purity: a second call gives an equal, independent map.
						v2, _ := ResourcesValues(in)
						controllerOf(t, v2)["deploymentMode"] = "mutated"
						if controllerOf(t, v)["deploymentMode"] != want {
							t.Error("values share state between calls")
						}
					})
				}
			}
		}
	}
}

func TestResourcesValuesErrors(t *testing.T) {
	if _, err := ResourcesValues(ValuesInput{Version: testVersion, Profile: "x", DeploymentMode: ModeRawDeployment}); err == nil {
		t.Error("unknown profile accepted")
	}
	if _, err := ResourcesValues(ValuesInput{Version: "v9.9.9", Profile: ProfileLocal, DeploymentMode: ModeRawDeployment}); err == nil {
		t.Error("unknown version accepted")
	}
	if _, err := ResourcesValues(ValuesInput{Version: testVersion, Profile: ProfileLocal, DeploymentMode: "x"}); err == nil {
		t.Error("unknown mode accepted")
	}
}

func TestTranslationTableCoversSupportedVersions(t *testing.T) {
	for _, v := range SupportedVersions {
		for _, m := range modes {
			got, err := DeploymentModeValue(v, m)
			if err != nil || got == "" {
				t.Errorf("version %s mode %s: %q, %v", v, m, got, err)
			}
		}
	}
	for v := range deploymentModeValues {
		if !slices.Contains(SupportedVersions, v) {
			t.Errorf("translation for unsupported version %s", v)
		}
	}
	if got, _ := DeploymentModeValue(testVersion, ModeRawDeployment); got != standardValue {
		t.Errorf("RawDeployment -> %q", got)
	}
	if got, _ := DeploymentModeValue(testVersion, ModeServerless); got != knativeValue {
		t.Errorf("Serverless -> %q", got)
	}
}

func TestSupportedVersionsSingleMinor(t *testing.T) {
	minors := map[string]bool{}
	for _, v := range SupportedVersions {
		parts := strings.Split(v, ".")
		minors[parts[0]+"."+parts[1]] = true
	}
	if len(minors) != 1 {
		t.Errorf("SupportedVersions spans %d minors: %v", len(minors), SupportedVersions)
	}
}

func decode(t *testing.T, manifest string) []*unstructured.Unstructured {
	t.Helper()
	r := utilyaml.NewYAMLReader(newReader(manifest))
	var out []*unstructured.Unstructured
	for {
		doc, err := r.Read()
		if err != nil {
			return out
		}
		obj := map[string]any{}
		if err := yaml.Unmarshal(doc, &obj); err != nil {
			t.Fatal(err)
		}
		if len(obj) > 0 {
			out = append(out, &unstructured.Unstructured{Object: obj})
		}
	}
}

const sample = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: foos.example.com
  annotations:
    helm.sh/resource-policy: keep
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: bars.example.com
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: cm
  labels:
    a: b
  annotations:
    postrenderer.helm.sh/postrender-filename: t/cm.yaml
`

func TestPostRenderer(t *testing.T) {
	run := func(strip bool) []*unstructured.Unstructured {
		out, err := PostRenderer{StripKeep: strip}.Run(bytes.NewBufferString(sample))
		if err != nil {
			t.Fatal(err)
		}
		return decode(t, out.String())
	}
	normal := run(false)
	if len(normal) != 3 {
		t.Fatalf("got %d objects", len(normal))
	}
	for _, o := range normal {
		if o.GetLabels()[ManagedLabel] != valueTrue {
			t.Errorf("%s missing managed label", o.GetName())
		}
		keep := o.GetAnnotations()[ResourcePolicyAnnotation] == "keep"
		if want := o.GetKind() == "CustomResourceDefinition"; keep != want {
			t.Errorf("normal mode %s %s: keep=%v want %v", o.GetKind(), o.GetName(), keep, want)
		}
	}
	if normal[2].GetLabels()["a"] != "b" || normal[2].GetAnnotations()["postrenderer.helm.sh/postrender-filename"] == "" {
		t.Error("existing labels or helm bookkeeping annotation lost")
	}
	for _, o := range run(true) {
		if o.GetLabels()[ManagedLabel] != valueTrue {
			t.Errorf("StripKeep %s missing managed label", o.GetName())
		}
		if _, ok := o.GetAnnotations()[ResourcePolicyAnnotation]; ok {
			t.Errorf("StripKeep %s still has keep", o.GetName())
		}
	}
}

func TestEmbeddedChartsLoad(t *testing.T) {
	for _, v := range SupportedVersions {
		for _, name := range []string{ChartCRD, ChartResources, ChartRuntimeConfigs} {
			ch, err := LoadChart(v, name)
			if err != nil {
				t.Fatal(err)
			}
			acc, err := chart.NewAccessor(ch)
			if err != nil {
				t.Fatal(err)
			}
			if acc.Name() != name {
				t.Errorf("chart name %q, want %q", acc.Name(), name)
			}
			if av := acc.MetadataAsMap()["AppVersion"]; av != v {
				t.Errorf("%s appVersion %v, want %s", name, av, v)
			}
		}
	}
	if _, err := LoadChart("v9.9.9", ChartCRD); err == nil {
		t.Error("missing chart did not error")
	}
}

func renderChart(t *testing.T, name string, values map[string]any) []*unstructured.Unstructured {
	t.Helper()
	ch, err := LoadChart(testVersion, name)
	if err != nil {
		t.Fatal(err)
	}
	rv, err := RenderValues(ch, name, "kserve", values)
	if err != nil {
		t.Fatal(err)
	}
	files, err := engine.Render(ch, rv)
	if err != nil {
		t.Fatalf("render %s: %v", name, err)
	}
	var all strings.Builder
	for name, f := range files {
		if strings.HasSuffix(name, "NOTES.txt") { // Helm does not put notes into the manifest
			continue
		}
		all.WriteString("\n---\n")
		all.WriteString(f)
	}
	out, err := PostRenderer{}.Run(bytes.NewBufferString(all.String()))
	if err != nil {
		t.Fatal(err)
	}
	return decode(t, out.String())
}

func TestRealRenderCRDChart(t *testing.T) {
	objs := renderChart(t, ChartCRD, nil)
	crds := 0
	for _, o := range objs {
		if o.GetKind() != "CustomResourceDefinition" {
			continue
		}
		crds++
		if o.GetAnnotations()[ResourcePolicyAnnotation] != "keep" || o.GetLabels()[ManagedLabel] != valueTrue {
			t.Errorf("CRD %s lacks keep/label", o.GetName())
		}
	}
	if crds != 6 {
		t.Errorf("rendered %d CRDs, want 6", crds)
	}
}

func TestRealRenderResourcesChart(t *testing.T) {
	for _, p := range profiles {
		for _, m := range modes {
			t.Run(p+"/"+m, func(t *testing.T) {
				vals, err := ResourcesValues(ValuesInput{Version: testVersion, Profile: p, DeploymentMode: m})
				if err != nil {
					t.Fatal(err)
				}
				objs := renderChart(t, ChartResources, vals)
				if len(objs) == 0 {
					t.Fatal("rendered nothing")
				}
				var deploys int
				var cfg string
				for _, o := range objs {
					if o.GetLabels()[ManagedLabel] != valueTrue {
						t.Errorf("%s %s lacks managed label", o.GetKind(), o.GetName())
					}
					if o.GetKind() == "Deployment" {
						deploys++
					}
					if o.GetKind() == "ConfigMap" && o.GetName() == "inferenceservice-config" {
						b, _ := yaml.Marshal(o.Object)
						cfg = string(b)
					}
				}
				if deploys == 0 {
					t.Error("no Deployment rendered")
				}
				want := map[string]string{ModeRawDeployment: standardValue, ModeServerless: knativeValue}[m]
				if !strings.Contains(cfg, want) {
					t.Errorf("inferenceservice-config does not mention deploymentMode %s", want)
				}
				if p == ProfileLocal && !strings.Contains(cfg, `\"disableIngressCreation\": true`) &&
					!strings.Contains(cfg, `"disableIngressCreation": true`) {
					t.Errorf("local profile did not reach ingress config")
				}
			})
		}
	}
}

func TestRealRenderRuntimeConfigsChart(t *testing.T) {
	if objs := renderChart(t, ChartRuntimeConfigs, nil); len(objs) != 0 {
		t.Fatalf("chart defaults render %d objects, want none (runtimes are disabled by default)", len(objs))
	}
	objs := renderChart(t, ChartRuntimeConfigs, RuntimeConfigsValues())
	runtimes := 0
	for _, o := range objs {
		if o.GetLabels()[ManagedLabel] != valueTrue {
			t.Errorf("%s %s lacks managed label", o.GetKind(), o.GetName())
		}
		if o.GetKind() == "ClusterServingRuntime" {
			runtimes++
		}
	}
	if runtimes == 0 {
		t.Error("no ClusterServingRuntime rendered with kserve.servingruntime.enabled=true")
	}
}

func TestRevisionOf(t *testing.T) {
	rel := &releasev1.Release{
		Name: "r", Version: 3, Manifest: "m",
		Info:  &releasev1.Info{Status: "deployed"},
		Chart: &chartv2.Chart{Metadata: &chartv2.Metadata{Name: "kserve-resources", AppVersion: testVersion}},
	}
	rev, err := revisionOf(rel)
	if err != nil {
		t.Fatal(err)
	}
	if rev.Number != 3 || rev.Status != StatusDeployed || rev.AppVersion != testVersion || rev.Manifest != "m" {
		t.Errorf("revision = %+v", rev)
	}
}

func newReader(s string) *bufio.Reader { return bufio.NewReader(strings.NewReader(s)) }
