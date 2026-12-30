package helm

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

const (
	// ManagedLabel marks every object rendered by the operator.
	ManagedLabel = "platform.kserveplatform.io/managed"
	valueTrue    = "true"
	// ResourcePolicyAnnotation with value "keep" makes Helm leave an object on uninstall.
	ResourcePolicyAnnotation = "helm.sh/resource-policy"
	resourcePolicyKeep       = "keep"
	kindCRD                  = "CustomResourceDefinition"
)

// PostRenderer labels all objects as managed and protects CRDs from deletion. It implements
// helm.sh/helm/v4/pkg/postrenderer.PostRenderer.
type PostRenderer struct {
	// StripKeep removes the keep annotation. Only the finalizer path sets it, so that an
	// explicit delete-CRDs uninstall can remove the CRDs.
	StripKeep bool
}

// Run adds the managed label to every object and, for CRDs, sets (or with StripKeep removes)
// the keep resource policy.
func (p PostRenderer) Run(rendered *bytes.Buffer) (*bytes.Buffer, error) {
	out := &bytes.Buffer{}
	reader := utilyaml.NewYAMLReader(bufio.NewReader(rendered))
	for {
		doc, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read rendered manifests: %w", err)
		}
		obj := map[string]any{}
		if err := yaml.Unmarshal(doc, &obj); err != nil {
			return nil, fmt.Errorf("parse rendered manifest: %w", err)
		}
		if len(obj) == 0 {
			continue
		}
		u := &unstructured.Unstructured{Object: obj}
		labels := u.GetLabels()
		if labels == nil {
			labels = map[string]string{}
		}
		labels[ManagedLabel] = valueTrue
		u.SetLabels(labels)
		if u.GetKind() == kindCRD {
			annotations := u.GetAnnotations()
			if annotations == nil {
				annotations = map[string]string{}
			}
			if p.StripKeep {
				delete(annotations, ResourcePolicyAnnotation)
			} else {
				annotations[ResourcePolicyAnnotation] = resourcePolicyKeep
			}
			u.SetAnnotations(annotations)
		}
		b, err := yaml.Marshal(u.Object)
		if err != nil {
			return nil, fmt.Errorf("marshal manifest: %w", err)
		}
		out.WriteString("---\n")
		out.Write(b)
	}
}
