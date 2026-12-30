package helm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart"
	chartcommon "helm.sh/helm/v4/pkg/chart/common"
	chartutil "helm.sh/helm/v4/pkg/chart/common/util"
	"helm.sh/helm/v4/pkg/kube"
	"helm.sh/helm/v4/pkg/release"
	releasecommon "helm.sh/helm/v4/pkg/release/common"
	releasev1 "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// MaxHistory is the number of release revisions kept per release.
const MaxHistory = 10

// Helm release statuses, as returned by release.Accessor.Status().
const (
	StatusDeployed        = string(releasecommon.StatusDeployed)
	StatusFailed          = string(releasecommon.StatusFailed)
	StatusPendingInstall  = string(releasecommon.StatusPendingInstall)
	StatusPendingUpgrade  = string(releasecommon.StatusPendingUpgrade)
	StatusPendingRollback = string(releasecommon.StatusPendingRollback)
)

// ErrReleaseNotFound is returned by Status, Manifest and Uninstall when the release has no history.
var ErrReleaseNotFound = errors.New("release not found")

// Revision is one Helm release revision.
type Revision struct {
	Number     int
	Status     string
	AppVersion string
	Manifest   string
	// Values are the user-supplied values the revision was installed with. Nil means unknown.
	Values map[string]any
}

// ReleaseState is the history summary the reconciler needs.
type ReleaseState struct {
	// Latest is the newest revision in any state, including pending-* and failed.
	Latest Revision
	// Deployed is the newest revision in state deployed, or nil. Use it for installedVersion
	// and as the explicit Rollback target.
	Deployed *Revision
	// Revisions holds every retained revision, oldest first. The reconciler uses it to find the
	// revision before an upgrade whose Helm call succeeded but whose workloads never became ready.
	Revisions []Revision
}

// Request describes an Install or Upgrade of one embedded chart.
type Request struct {
	// Name is both the Helm release name and the embedded chart name (ChartCRD or ChartResources).
	Name    string
	Version string
	Values  map[string]any
	// StripKeep renders without the keep annotation on CRDs. Finalizer path only.
	StripKeep bool
}

// Client is the operator's view of Helm. All mutating calls return without waiting for chart
// resources to become ready; progress is observed through Status.
type Client interface {
	// Status returns ErrReleaseNotFound when the release has no history.
	Status(ctx context.Context, name string) (*ReleaseState, error)
	Install(ctx context.Context, req Request) error
	Upgrade(ctx context.Context, req Request) error
	// Rollback restores the given revision explicitly; never rely on Helm's "previous revision".
	Rollback(ctx context.Context, name string, revision int) error
	// Uninstall is idempotent: a missing release is not an error.
	Uninstall(ctx context.Context, name string) error
	// Manifest returns the manifest of the latest deployed revision.
	Manifest(ctx context.Context, name string) (string, error)
}

// Config configures the real Helm client.
type Config struct {
	// RESTConfig is the cluster connection.
	RESTConfig *rest.Config
	// StorageNamespace holds the Helm release Secrets (the operator namespace).
	StorageNamespace string
	// TargetNamespace is the namespace the charts install into.
	TargetNamespace string
	// Timeout bounds hook waits and API calls inside one Helm operation. Zero means 5 minutes.
	Timeout time.Duration
}

type helmClient struct {
	cfg Config
}

// NewClient returns the real Helm v4 client: Secret storage in StorageNamespace, MaxHistory=10,
// server-side apply, and WaitStrategy=HookOnly so no call blocks on chart resource readiness.
func NewClient(cfg Config) Client {
	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Minute
	}
	return &helmClient{cfg: cfg}
}

func (c *helmClient) config() (*action.Configuration, error) {
	ac := action.NewConfiguration()
	if err := ac.Init(newGetter(c.cfg.RESTConfig, c.cfg.TargetNamespace), c.cfg.StorageNamespace, "secret"); err != nil {
		return nil, fmt.Errorf("init helm configuration: %w", err)
	}
	return ac, nil
}

func revisionOf(rel release.Releaser) (Revision, error) {
	acc, err := release.NewAccessor(rel)
	if err != nil {
		return Revision{}, err
	}
	rev := Revision{Number: acc.Version(), Status: acc.Status(), Manifest: acc.Manifest()}
	if v1, ok := rel.(*releasev1.Release); ok {
		rev.Values = v1.Config
	}
	if ch, err := chart.NewAccessor(acc.Chart()); err == nil {
		if v, ok := ch.MetadataAsMap()["AppVersion"].(string); ok {
			rev.AppVersion = v
		}
	}
	return rev, nil
}

func (c *helmClient) Status(_ context.Context, name string) (*ReleaseState, error) {
	ac, err := c.config()
	if err != nil {
		return nil, err
	}
	history, err := action.NewHistory(ac).Run(name)
	if err != nil {
		if errors.Is(err, driver.ErrReleaseNotFound) {
			return nil, ErrReleaseNotFound
		}
		return nil, fmt.Errorf("history %s: %w", name, err)
	}
	var state ReleaseState
	for _, rel := range history {
		rev, err := revisionOf(rel)
		if err != nil {
			return nil, fmt.Errorf("read revision of %s: %w", name, err)
		}
		state.Revisions = append(state.Revisions, rev)
		if rev.Number >= state.Latest.Number {
			state.Latest = rev
		}
		if rev.Status == StatusDeployed && (state.Deployed == nil || rev.Number > state.Deployed.Number) {
			r := rev
			state.Deployed = &r
		}
	}
	if state.Latest.Number == 0 {
		return nil, ErrReleaseNotFound
	}
	slices.SortFunc(state.Revisions, func(a, b Revision) int { return a.Number - b.Number })
	return &state, nil
}

func (c *helmClient) Install(ctx context.Context, req Request) error {
	ch, err := LoadChart(req.Version, req.Name)
	if err != nil {
		return err
	}
	ac, err := c.config()
	if err != nil {
		return err
	}
	i := action.NewInstall(ac)
	i.ReleaseName = req.Name
	i.Namespace = c.cfg.TargetNamespace
	i.CreateNamespace = true
	i.ServerSideApply = true
	i.WaitStrategy = kube.HookOnlyStrategy
	i.Timeout = c.cfg.Timeout
	i.PostRenderer = PostRenderer{StripKeep: req.StripKeep}
	if _, err := i.RunWithContext(ctx, ch, req.Values); err != nil {
		return fmt.Errorf("install %s: %w", req.Name, err)
	}
	return nil
}

func (c *helmClient) Upgrade(ctx context.Context, req Request) error {
	ch, err := LoadChart(req.Version, req.Name)
	if err != nil {
		return err
	}
	ac, err := c.config()
	if err != nil {
		return err
	}
	u := action.NewUpgrade(ac)
	u.Namespace = c.cfg.TargetNamespace
	u.ServerSideApply = valueTrue
	u.WaitStrategy = kube.HookOnlyStrategy
	u.Timeout = c.cfg.Timeout
	u.MaxHistory = MaxHistory
	u.PostRenderer = PostRenderer{StripKeep: req.StripKeep}
	if _, err := u.RunWithContext(ctx, req.Name, ch, req.Values); err != nil {
		return fmt.Errorf("upgrade %s: %w", req.Name, err)
	}
	return nil
}

func (c *helmClient) Rollback(_ context.Context, name string, revision int) error {
	if revision <= 0 {
		return fmt.Errorf("rollback %s: explicit revision required, got %d", name, revision)
	}
	ac, err := c.config()
	if err != nil {
		return err
	}
	r := action.NewRollback(ac)
	r.Version = revision
	r.ServerSideApply = valueTrue
	r.WaitStrategy = kube.HookOnlyStrategy
	r.Timeout = c.cfg.Timeout
	r.MaxHistory = MaxHistory
	if err := r.Run(name); err != nil {
		return fmt.Errorf("rollback %s to revision %d: %w", name, revision, err)
	}
	return nil
}

func (c *helmClient) Uninstall(_ context.Context, name string) error {
	ac, err := c.config()
	if err != nil {
		return err
	}
	u := action.NewUninstall(ac)
	u.IgnoreNotFound = true
	u.WaitStrategy = kube.HookOnlyStrategy
	u.Timeout = c.cfg.Timeout
	if _, err := u.Run(name); err != nil {
		return fmt.Errorf("uninstall %s: %w", name, err)
	}
	return nil
}

func (c *helmClient) Manifest(ctx context.Context, name string) (string, error) {
	st, err := c.Status(ctx, name)
	if err != nil {
		return "", err
	}
	if st.Deployed == nil {
		return "", fmt.Errorf("manifest %s: no deployed revision", name)
	}
	return st.Deployed.Manifest, nil
}

// RenderValues merges chart defaults with values for an embedded chart, as Helm would for an
// install, without a cluster. Tests use it with the Helm engine.
func RenderValues(ch chart.Charter, releaseName, namespace string, values map[string]any) (chartcommon.Values, error) {
	return chartutil.ToRenderValues(ch, values, chartcommon.ReleaseOptions{
		Name: releaseName, Namespace: namespace, Revision: 1, IsInstall: true,
	}, chartcommon.DefaultCapabilities)
}

// getter adapts a rest.Config to Helm's RESTClientGetter.
type getter struct {
	cfg       *rest.Config
	namespace string
}

func newGetter(cfg *rest.Config, namespace string) *getter {
	return &getter{cfg: cfg, namespace: namespace}
}

func (g *getter) ToRESTConfig() (*rest.Config, error) { return rest.CopyConfig(g.cfg), nil }

func (g *getter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	dc, err := discovery.NewDiscoveryClientForConfig(g.cfg)
	if err != nil {
		return nil, err
	}
	return memory.NewMemCacheClient(dc), nil
}

func (g *getter) ToRESTMapper() (meta.RESTMapper, error) {
	dc, err := g.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}
	return restmapper.NewDeferredDiscoveryRESTMapper(dc), nil
}

func (g *getter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return clientcmd.NewDefaultClientConfig(*clientcmdapi.NewConfig(),
		&clientcmd.ConfigOverrides{Context: clientcmdapi.Context{Namespace: g.namespace}})
}
