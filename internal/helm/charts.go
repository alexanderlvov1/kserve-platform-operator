package helm

import (
	"embed"
	"fmt"

	"helm.sh/helm/v4/pkg/chart"
	"helm.sh/helm/v4/pkg/chart/loader"
)

// Release and chart names. Each release is installed from the chart of the same name.
const (
	ChartCRD       = "kserve-crd"
	ChartResources = "kserve-resources"
	// ChartRuntimeConfigs ships the ClusterServingRuntimes. It is installed after kserve-resources.
	ChartRuntimeConfigs = "kserve-runtime-configs"
)

//go:embed charts/*/*.tgz
var chartFS embed.FS

// LoadChart loads an embedded chart archive, for example LoadChart("v0.21.0", ChartResources).
func LoadChart(version, name string) (chart.Charter, error) {
	f, err := chartFS.Open(fmt.Sprintf("charts/%s/%s-%s.tgz", version, name, version))
	if err != nil {
		return nil, fmt.Errorf("open embedded chart %s %s: %w", name, version, err)
	}
	defer func() { _ = f.Close() }()
	ch, err := loader.LoadArchive(f)
	if err != nil {
		return nil, fmt.Errorf("load chart %s %s: %w", name, version, err)
	}
	return ch, nil
}
