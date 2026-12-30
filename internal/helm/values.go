package helm

import "fmt"

const (
	resCPU    = "cpu"
	resMemory = "memory"
)

// Profiles as spelled in the KServePlatform spec.
const (
	ProfileLocal      = "local"
	ProfileEnterprise = "enterprise"
)

// ValuesInput is the part of the KServePlatform spec that influences chart values.
type ValuesInput struct {
	Version        string
	Profile        string
	DeploymentMode string
	// GPU and Observability do not change kserve-resources v0.21.0 values: GPU only drives
	// namespace quota and a capacity check. Observability drives a ServiceMonitor and a Grafana
	// dashboard ConfigMap that the reconciler applies itself, because the chart has no switch
	// for either.
	GPU           bool
	Observability bool
}

// RuntimeConfigsValues returns the values for the kserve-runtime-configs release. The chart
// ships no ClusterServingRuntime unless kserve.servingruntime.enabled is set.
func RuntimeConfigsValues() map[string]any {
	return map[string]any{"kserve": map[string]any{"servingruntime": map[string]any{"enabled": true}}}
}

// ResourcesValues returns the values for the kserve-resources release. It is pure: the same
// input always yields a fresh, equal map.
//
//   - local: chart default controller requests, gateway.disableIngressCreation=true (no ingress
//     controller on kind).
//   - enterprise: larger controller requests and limits; Gateway API for RawDeployment
//     (Gateway API CRDs are a prerequisite). The v0.21.0 chart exposes no controller replica
//     count, so enterprise cannot raise replicas through values.
func ResourcesValues(in ValuesInput) (map[string]any, error) {
	mode, err := DeploymentModeValue(in.Version, in.DeploymentMode)
	if err != nil {
		return nil, err
	}
	gateway := map[string]any{}
	controller := map[string]any{"deploymentMode": mode, "gateway": gateway}

	switch in.Profile {
	case ProfileLocal:
		gateway["disableIngressCreation"] = true
		controller["resources"] = map[string]any{
			"requests": map[string]any{resCPU: "100m", resMemory: "300Mi"},
			"limits":   map[string]any{resCPU: "100m", resMemory: "300Mi"},
		}
	case ProfileEnterprise:
		gateway["disableIngressCreation"] = false
		if in.DeploymentMode == ModeRawDeployment {
			gateway["ingressGateway"] = map[string]any{"enableGatewayApi": true}
		}
		controller["resources"] = map[string]any{
			"requests": map[string]any{resCPU: "500m", resMemory: "512Mi"},
			"limits":   map[string]any{resCPU: "1", resMemory: "1Gi"},
		}
	default:
		return nil, fmt.Errorf("unknown profile %q", in.Profile)
	}
	return map[string]any{"kserve": map[string]any{"controller": controller}}, nil
}
